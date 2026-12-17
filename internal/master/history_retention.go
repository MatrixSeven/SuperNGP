package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"super-ngp/internal/protocol"
)

type historyPolicy struct {
	Days int `json:"days"`
	Keep int `json:"keep"`
}

func revisionRetention(db queryer) (historyPolicy, error) {
	v, e := load[historyPolicy](db, "system", "revision-retention")
	if errors.Is(e, sql.ErrNoRows) {
		return historyPolicy{Days: 30, Keep: 20}, nil
	}
	return v, e
}

func (s *Server) historyRoutes() {
	s.route("GET /api/history-retention", true, func(http.ResponseWriter, *http.Request) (any, error) { return revisionRetention(s.db) })
	s.route("PUT /api/history-retention", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var p historyPolicy
		if e := read(r, &p); e != nil {
			return nil, e
		}
		if p.Days < 1 || p.Days > 3650 || p.Keep < 1 || p.Keep > 1000 {
			return nil, problem(400, "保留天数须在 1–3650 之间，每个节点至少保留 1–1000 条")
		}
		return p, put(s.db, "system", "revision-retention", p)
	})
	s.route("POST /api/history-retention/prune", true, func(http.ResponseWriter, *http.Request) (any, error) {
		n, e := s.pruneHistory()
		return map[string]int64{"removed": n}, e
	})
}

// HTTP-01 deployment temporarily creates configuration revisions across all
// public ingress nodes. Keep their entire history until the job has settled.
func activeCertificateNodes(db queryer) (map[string]bool, error) {
	rows, e := db.Query("SELECT worker,body FROM http01_jobs WHERE status='active'")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	protected := map[string]bool{}
	for rows.Next() {
		var worker string
		var body []byte
		if e := rows.Scan(&worker, &body); e != nil {
			return nil, e
		}
		var j http01Job
		if e := json.Unmarshal(body, &j); e != nil {
			return nil, e
		}
		protected[worker] = true
		for _, ids := range j.Ingress {
			for _, id := range ids {
				protected[id] = true
			}
		}
	}
	return protected, rows.Err()
}

func (s *Server) pruneHistory() (int64, error) {
	var removed int64
	e := transaction(s.db, func(tx *sql.Tx) error {
		p, e := revisionRetention(tx)
		if e != nil {
			return e
		}
		protected, e := activeCertificateNodes(tx)
		if e != nil {
			return e
		}
		ms, e := list[migration](tx, "migration")
		if e != nil {
			return e
		}
		for _, m := range ms {
			if activeMigration(m) || m.Status == "committed" {
				protected[m.SourceID] = true
				protected[m.TargetID] = true
			}
		}
		nodes, e := list[Node](tx, "node")
		if e != nil {
			return e
		}
		cutoff := time.Now().AddDate(0, 0, -p.Days).Unix()
		for _, n := range nodes {
			if protected[n.ID] || n.recovering() {
				continue
			}
			// A disconnected Worker may be on any revision newer than its last
			// acknowledgment. This includes the entire history before its first receipt.
			keepUnconfirmed := n.RetiredAt == nil && n.OS != ""
			res, e := tx.Exec(`DELETE FROM revisions WHERE worker=? AND created<? AND id NOT IN (?,?,?)
				AND (NOT ? OR id<?)
				AND id < coalesce((SELECT id FROM revisions WHERE worker=? ORDER BY id DESC LIMIT 1 OFFSET ?),0)`,
				n.ID, cutoff, n.AppliedRevision, n.DesiredRevision, n.AttemptedRevision, keepUnconfirmed, n.AppliedRevision, n.ID, p.Keep-1)
			if e != nil {
				return e
			}
			count, e := res.RowsAffected()
			if e != nil {
				return e
			}
			removed += count
		}
		if removed > 0 {
			return pruneNetworks(tx, "")
		}
		return nil
	})
	return removed, e
}

// Persist deletion intent beside the metadata change. If the process dies after
// committing it, the maintenance pass finishes unlinking this exact release ID.
func (s *Server) deleteRelease(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	e := transaction(s.db, func(tx *sql.Tx) error {
		release, e := load[protocol.Release](tx, "release", id)
		if errors.Is(e, sql.ErrNoRows) {
			if _, e = load[string](tx, "release-gc", id); e == nil {
				return nil
			}
		}
		if e != nil {
			return e
		}
		nodes, e := list[Node](tx, "node")
		if e != nil {
			return e
		}
		if err := releaseInUse(nodes, release); err != nil {
			return err
		}
		return queueReleaseRemoval(tx, nodes, release.ID)
	})
	if e != nil {
		return nil, e
	}
	return ok(), s.unlinkRelease(id)
}

func releaseInUse(nodes []Node, release protocol.Release) error {
	for _, n := range nodes {
		if n.RetiredAt != nil {
			continue
		}
		samePlatform := n.OS == release.OS && n.Arch == release.Arch
		if (n.ReleaseID == release.ID && n.UpgradeStatus != "failed") || (samePlatform && normalizeVersion(n.Version) == normalizeVersion(release.Version)) {
			return problem(409, "Worker %s 仍在使用或已分配此升级包", n.Name)
		}
		if samePlatform && n.recovering() {
			return problem(409, "同平台 Worker %s 正在恢复对账", n.Name)
		}
	}
	return nil
}

func queueReleaseRemoval(tx *sql.Tx, nodes []Node, id string) error {
	for _, n := range nodes {
		if n.RetiredAt != nil || n.ReleaseID != id {
			continue
		}
		// A failed assignment no longer downloads. Drop its stale reference with the package.
		n.ReleaseID, n.ExpectedVersion, n.UpgradeAttempt, n.UpgradeStatus, n.UpgradeError = "", "", "", "", ""
		n.UpgradeTransfer = nil
		if err := put(tx, "node", n.ID, n); err != nil {
			return err
		}
	}
	if err := put(tx, "release-gc", id, id); err != nil {
		return err
	}
	return remove(tx, "release", id)
}
func (s *Server) unlinkRelease(id string) error {
	if e := os.Remove(filepath.Join(s.opts.DataDir, "releases", id)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	_, e := s.db.Exec("DELETE FROM objects WHERE kind='release-gc' AND id=?", id)
	return e
}
