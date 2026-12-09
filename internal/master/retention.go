package master

import (
	"database/sql"
	"encoding/csv"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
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
func exportReport(w http.ResponseWriter, rows []reportRow) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="super-ngp-report.csv"`)
	if _, err := w.Write([]byte{0xef, 0xbb, 0xbf}); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if e := cw.Write([]string{"ID", "名称", "请求数", "4xx", "5xx", "流量字节", "平均延迟 ms", "CPU %", "内存 %", "平均连接数", "每秒请求"}); e != nil {
		return e
	}
	number := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	cell := func(v string) string {
		if strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\n") || strings.HasPrefix(v, "\r") || strings.HasPrefix(strings.TrimSpace(v), "=") || strings.HasPrefix(strings.TrimSpace(v), "+") || strings.HasPrefix(strings.TrimSpace(v), "-") || strings.HasPrefix(strings.TrimSpace(v), "@") {
			return "'" + v
		}
		return v
	}
	for _, v := range rows {
		if e := cw.Write([]string{cell(v.ID), cell(v.Name), strconv.FormatInt(v.Requests, 10), strconv.FormatInt(v.Errors4xx, 10), strconv.FormatInt(v.Errors5xx, 10), strconv.FormatInt(v.Bytes, 10), number(v.AvgLatencyMS), number(v.CPUPercent), number(v.MemoryPercent), strconv.FormatInt(v.Connections, 10), number(v.RequestsPerSecond)}); e != nil {
			return e
		}
	}
	cw.Flush()
	return cw.Error()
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
