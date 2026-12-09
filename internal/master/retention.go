package master

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"
)

type retentionPolicy struct {
	Days int `json:"days"`
}

func retention(db queryer) (retentionPolicy, error) {
	v, e := load[retentionPolicy](db, "system", "retention")
	if errors.Is(e, sql.ErrNoRows) {
		return retentionPolicy{Days: 7}, nil
	}
	return v, e
}
func (s *Server) retentionRoutes() {
	s.historyRoutes()
	s.route("GET /api/retention", true, func(http.ResponseWriter, *http.Request) (any, error) {
		policy, err := retention(s.db)
		next := s.maintenanceStarted.Add((time.Since(s.maintenanceStarted)/time.Minute + 1) * time.Minute)
		return struct {
			retentionPolicy
			NextMaintenance time.Time `json:"nextMaintenance"`
		}{policy, next}, err
	})
	s.route("PUT /api/retention", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var v retentionPolicy
		if e := read(r, &v); e != nil {
			return nil, e
		}
		if v.Days < 1 || v.Days > 90 {
			return nil, problem(400, "指标保留天数应在 1 到 90 之间")
		}
		e := transaction(s.db, func(tx *sql.Tx) error {
			if e := put(tx, "system", "retention", v); e != nil {
				return e
			}
			_, e := tx.Exec("DELETE FROM samples WHERE time<?", time.Now().AddDate(0, 0, -v.Days).UnixMilli())
			return e
		})
		return v, e
	})
}
func (s *Server) maintainNodes() {
	if err := s.expireBlacklist(time.Now()); err != nil {
		log.Printf("blacklist expiry: %v", err)
	}
	nodes, e := list[Node](s.db, "node")
	if e != nil {
		return
	}
	for _, n := range nodes {
		if nodeStatus(n).Status == "offline" && !n.LastSeen.IsZero() {
			s.notice("offline:"+n.ID, "node_offline", "Worker 心跳中断", n.Name+" 最近心跳 "+n.LastSeen.Format(time.RFC3339))
		}
	}
	v, e := retention(s.db)
	if e == nil {
		_, _ = s.db.Exec("DELETE FROM samples WHERE time<?", time.Now().AddDate(0, 0, -v.Days).UnixMilli())
		// Offline backlogs and fast-reporting agents must not exceed the per-node quota.
		for _, n := range nodes {
			_, _ = s.db.Exec("DELETE FROM samples WHERE worker=? AND time<=(SELECT time FROM samples WHERE worker=? ORDER BY time DESC LIMIT 1 OFFSET ?)", n.ID, n.ID, v.Days*8640)
		}
	}
	_, _ = s.db.Exec("DELETE FROM blacklist_hit_samples WHERE time<?", time.Now().Add(-24*time.Hour).UnixMilli())
	if _, err := s.pruneHistory(); err != nil {
		log.Printf("revision retention: %v", err)
	}
	if err := s.retireOldReleases(); err != nil {
		log.Printf("release retention: %v", err)
	}
	if pending, err := list[string](s.db, "release-gc"); err == nil {
		for _, id := range pending {
			if err := s.unlinkRelease(id); err != nil {
				log.Printf("remove retired release %s: %v", id, err)
			}
		}
	}

}
