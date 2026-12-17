package master

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Control-plane objects share the same transactional store so that assignment,
// snapshot creation and desired revision can change together. Time series use
// separate indexed tables and have independent retention.
type queryer interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func openStore(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "master.db")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// On a new database this enables page reclamation without rewriting existing databases.
	if info, err := os.Stat(path); err == nil && info.Size() == 0 {
		if _, err = db.Exec("PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
			db.Close()
			return nil, err
		}
	}
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=5000;
		CREATE TABLE IF NOT EXISTS network_files (digest TEXT PRIMARY KEY, data BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS objects (kind TEXT NOT NULL, id TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(kind,id));
		CREATE INDEX IF NOT EXISTS auto_ban_released ON objects(kind,json_extract(CAST(body AS TEXT),'$.updatedAt'))
			WHERE kind='blacklist-removed' AND json_extract(CAST(body AS TEXT),'$.automatic')=1;
		CREATE TABLE IF NOT EXISTS auth (worker TEXT PRIMARY KEY, join_hash TEXT UNIQUE, token_hash TEXT, expires INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS http01_jobs (id TEXT PRIMARY KEY, certificate TEXT NOT NULL, worker TEXT NOT NULL, deadline INTEGER NOT NULL, status TEXT NOT NULL, body BLOB NOT NULL, result TEXT NOT NULL DEFAULT '');
		CREATE UNIQUE INDEX IF NOT EXISTS one_active_http01_job ON http01_jobs(certificate) WHERE status='active';
		CREATE INDEX IF NOT EXISTS http01_worker_jobs ON http01_jobs(worker,status,deadline);
		CREATE TABLE IF NOT EXISTS http01_challenges (domain TEXT NOT NULL, token TEXT NOT NULL, job TEXT NOT NULL, authorization TEXT NOT NULL, PRIMARY KEY(domain,token));
		CREATE INDEX IF NOT EXISTS http01_job_challenges ON http01_challenges(job);
		CREATE TABLE IF NOT EXISTS wechat_tickets (digest TEXT PRIMARY KEY, expires INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS sessions (hash TEXT PRIMARY KEY, expires INTEGER NOT NULL, user_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE IF NOT EXISTS revisions (id INTEGER PRIMARY KEY AUTOINCREMENT, worker TEXT NOT NULL, created INTEGER NOT NULL, body BLOB NOT NULL);
		CREATE INDEX IF NOT EXISTS revision_worker ON revisions(worker,id);
		CREATE TABLE IF NOT EXISTS samples (worker TEXT NOT NULL, time INTEGER NOT NULL, body BLOB NOT NULL, PRIMARY KEY(worker,time));
		CREATE INDEX IF NOT EXISTS samples_time ON samples(time);
		CREATE TABLE IF NOT EXISTS blacklist_hit_samples (worker TEXT NOT NULL, time INTEGER NOT NULL, hits TEXT NOT NULL, PRIMARY KEY(worker,time));
		CREATE INDEX IF NOT EXISTS blacklist_hit_samples_time ON blacklist_hit_samples(time);
		CREATE INDEX IF NOT EXISTS auth_session ON auth(token_hash);
		CREATE TABLE IF NOT EXISTS notices (id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT NOT NULL, created INTEGER NOT NULL, body BLOB NOT NULL);
		CREATE INDEX IF NOT EXISTS notice_key ON notices(key,created);
		CREATE TABLE IF NOT EXISTS deliveries (id INTEGER PRIMARY KEY AUTOINCREMENT, created INTEGER NOT NULL, body BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS notification_outbox (id TEXT PRIMARY KEY, event_id TEXT NOT NULL, channel TEXT NOT NULL, created INTEGER NOT NULL, next_at INTEGER NOT NULL, body BLOB NOT NULL, UNIQUE(event_id, channel));
		CREATE INDEX IF NOT EXISTS notification_outbox_due ON notification_outbox(next_at);
		CREATE TABLE IF NOT EXISTS uptime_beats (monitor_id TEXT NOT NULL, ts INTEGER NOT NULL, status INTEGER NOT NULL, latency_ms INTEGER NOT NULL, code INTEGER NOT NULL, msg TEXT NOT NULL DEFAULT '', PRIMARY KEY(monitor_id,ts)) WITHOUT ROWID;
		CREATE TABLE IF NOT EXISTS uptime_incidents (id TEXT PRIMARY KEY, monitor_id TEXT NOT NULL, started_at INTEGER NOT NULL, resolved_at INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '');
		CREATE INDEX IF NOT EXISTS uptime_incidents_monitor ON uptime_incidents(monitor_id,started_at DESC);
	`)
	if err != nil {
		db.Close()
		return nil, err
	}
	var userIDColumn int
	if err = db.QueryRow("SELECT count(*) FROM pragma_table_info('sessions') WHERE name='user_id'").Scan(&userIDColumn); err == nil && userIDColumn == 0 {
		_, err = db.Exec("ALTER TABLE sessions ADD COLUMN user_id TEXT NOT NULL DEFAULT ''")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func load[T any](db queryer, kind, id string) (T, error) {
	var result T
	var body []byte
	if err := db.QueryRow("SELECT body FROM objects WHERE kind=? AND id=?", kind, id).Scan(&body); err != nil {
		return result, err
	}
	return result, json.Unmarshal(body, &result)
}
func list[T any](db queryer, kind string) ([]T, error) {
	return queryJSON[T](db, "SELECT body FROM objects WHERE kind=? ORDER BY rowid", kind)
}
func queryJSON[T any](db queryer, query string, args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		var body []byte
		var item T
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &item); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
func put(db queryer, kind, id string, item any) error {
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = db.Exec("INSERT INTO objects(kind,id,body) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body", kind, id, body)
	return err
}
func remove(db queryer, kind, id string) error {
	res, err := db.Exec("DELETE FROM objects WHERE kind=? AND id=?", kind, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
func transaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func secret(size int) string {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}
func id() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}
func hash(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }
func problem(code int, pattern string, args ...any) error {
	return &apiError{code, fmt.Sprintf(pattern, args...)}
}
func statusOf(err error) (int, string) {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae.status, ae.message
	case errors.Is(err, sql.ErrNoRows):
		return 404, "记录不存在"
	default:
		return 500, "存储或服务操作失败"
	}
}
