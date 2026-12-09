package master

import (
	"database/sql"
	"encoding/json"
	"time"

	"super-ngp/internal/protocol"
)

func recordBlacklistHits(tx *sql.Tx, node string, sample *protocol.Metrics) error {
	if len(sample.BlocklistHits) == 0 || sample.Time.Before(time.Now().Add(-24*time.Hour)) {
		return nil
	}
	raw, err := json.Marshal(sample.BlocklistHits)
	if err != nil {
		return err
	}
	// The Worker resends a sample until it receives an acknowledgment.
	_, err = tx.Exec(`INSERT OR IGNORE INTO blacklist_hit_samples(worker,time,hits) VALUES(?,?,?)`, node, sample.Time.UnixMilli(), string(raw))
	return err
}

func (s *Server) recentBlacklistHits() (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT hit.key, SUM(hit.value)
		FROM blacklist_hit_samples AS sample, json_each(sample.hits) AS hit
		WHERE sample.time >= ? AND hit.value > 0 GROUP BY hit.key`, time.Now().Add(-24*time.Hour).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := make(map[string]int64)
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		hits[id] = count
	}
	return hits, rows.Err()
}
