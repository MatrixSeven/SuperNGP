package master

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"
)

type uptimeIncident struct {
	ID         string `json:"id"`
	StartedAt  int64  `json:"startedAt"`
	ResolvedAt int64  `json:"resolvedAt"`
	Reason     string `json:"reason"`
}

type uptimeBucket struct {
	TS         int64    `json:"ts"`
	AvgLatency *float64 `json:"avgLatency,omitempty"`
	MaxLatency *int     `json:"maxLatency,omitempty"`
	DownCount  int      `json:"downCount"`
	Pending    int      `json:"pendingCount"`
	latencySum int
	count      int
}

type uptimeHistoryView struct {
	From         int64            `json:"from"`
	To           int64            `json:"to"`
	Buckets      []uptimeBucket   `json:"buckets"`
	Recent       []uptimeBeat     `json:"recent"`
	Incidents    []uptimeIncident `json:"incidents"`
	AvgLatency   *float64         `json:"avgLatency,omitempty"`
	P95          *int             `json:"p95,omitempty"`
	MaxLatency   *int             `json:"maxLatency,omitempty"`
	Availability *float64         `json:"availability,omitempty"`
}

func (e *uptimeEntry) warm(db *sql.DB, after int64) error {
	rows, err := db.Query(`SELECT ts,status,latency_ms,code,msg FROM uptime_beats
		WHERE monitor_id=? AND ts>=? ORDER BY ts DESC LIMIT 60`, e.monitor.ID, after)
	if err != nil {
		return err
	}
	var recent []uptimeBeat
	for rows.Next() {
		var b uptimeBeat
		if err := rows.Scan(&b.TS, &b.Status, &b.LatencyMS, &b.Code, &b.Msg); err != nil {
			rows.Close()
			return err
		}
		recent = append(recent, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	slices.Reverse(recent)
	for _, b := range recent {
		e.append(b)
	}
	rows, err = db.Query(`SELECT ts/60, SUM(CASE WHEN status!=0 THEN (1 << (ts%60)) ELSE 0 END), SUM(1 << (ts%60)) FROM uptime_beats
		WHERE monitor_id=? AND ts>=? GROUP BY ts/60`, e.monitor.ID, after/60*60)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var minute int64
		var count uptimeMinute
		if err := rows.Scan(&minute, &count.good, &count.total); err != nil {
			return err
		}
		e.minutes[minute] = count
	}
	return rows.Err()
}

func updateUptimeIncident(db queryer, kind, id, monitorID string, now int64, reason string) error {
	switch kind {
	case "uptime_down":
		if _, err := db.Exec("INSERT INTO uptime_incidents(id,monitor_id,started_at,reason) VALUES(?,?,?,?)", id, monitorID, now, reason); err != nil {
			return err
		}
		_, err := db.Exec(`DELETE FROM uptime_incidents WHERE monitor_id=? AND resolved_at>0 AND id IN
			(SELECT id FROM uptime_incidents WHERE monitor_id=? ORDER BY started_at DESC,id DESC LIMIT -1 OFFSET 50)`, monitorID, monitorID)
		return err
	case "uptime_recovered":
		_, err := db.Exec("UPDATE uptime_incidents SET resolved_at=? WHERE id=?", now, id)
		return err
	default:
		return nil
	}
}

func uptimeAlert(m uptimeMonitor, result uptimeResult, kind, incidentID string, downSince int64) alertEvent {
	target := m.Host
	if m.Type == "tcp" {
		target = net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	}
	if destination, valid := uptimeURL(m.URL); valid && (m.Type == "http" || m.Type == "keyword") {
		destination.RawQuery, destination.ForceQuery = "", false
		target = destination.String()
	}
	title := "服务故障"
	downtime := max(result.TS-downSince, 0)
	if kind == "uptime_recovered" {
		title = "服务恢复"
	} else if kind == "uptime_reminder" {
		title = "服务持续故障"
	}
	message := fmt.Sprintf("%s · %s", m.Name, target)
	if kind != "uptime_down" {
		message += " · 故障持续 " + (time.Duration(downtime) * time.Second).String()
	}
	if result.Code > 0 {
		message += fmt.Sprintf(" · HTTP %d", result.Code)
	}
	if result.Status == beatUp {
		message += fmt.Sprintf(" · %d ms", result.LatencyMS)
	} else if result.Msg != "" {
		message += " · " + result.Msg
	}
	return alertEvent{ID: id(), Type: kind, Title: title, Message: message, Time: time.Unix(result.TS, 0).UTC(),
		Resource: "monitor", ResourceID: m.ID, IncidentID: incidentID, Target: target, Code: result.Code,
		LatencyMS: result.LatencyMS, DowntimeSeconds: downtime}
}

func (s *Server) uptimeHistory(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.uptime.mu.Lock()
	_, found := s.uptime.entries[id]
	s.uptime.mu.Unlock()
	if !found {
		return nil, sql.ErrNoRows
	}
	now := time.Now().Unix()
	result, err := readUptimeHistory(r.Context(), s.db, id, now)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT id,started_at,resolved_at,reason FROM uptime_incidents
		WHERE monitor_id=? AND (resolved_at=0 OR started_at>=?) ORDER BY started_at DESC,id DESC LIMIT 50`,
		id, now-7*86400)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var incident uptimeIncident
		if err := rows.Scan(&incident.ID, &incident.StartedAt, &incident.ResolvedAt, &incident.Reason); err != nil {
			return nil, err
		}
		result.Incidents = append(result.Incidents, incident)
	}
	return result, rows.Err()
}

func readUptimeHistory(ctx context.Context, db *sql.DB, monitorID string, now int64) (uptimeHistoryView, error) {
	const buckets = 180
	const bucketSeconds = 86400 / buckets
	result := uptimeHistoryView{From: now - 86400, To: now, Buckets: make([]uptimeBucket, buckets),
		Recent: []uptimeBeat{}, Incidents: []uptimeIncident{}}
	for i := range result.Buckets {
		result.Buckets[i].TS = result.From + int64(i*bucketSeconds)
	}
	rows, err := db.QueryContext(ctx, `SELECT ts,status,latency_ms,code,msg FROM uptime_beats WHERE monitor_id=? AND ts>=? AND ts<=?
		ORDER BY ts DESC`, monitorID, result.From, result.To)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	latencies := make([]int, 0, 1500)
	total, down, sum := 0, 0, 0
	for rows.Next() {
		var b uptimeBeat
		if err := rows.Scan(&b.TS, &b.Status, &b.LatencyMS, &b.Code, &b.Msg); err != nil {
			return result, err
		}
		total++
		if len(result.Recent) < 50 {
			result.Recent = append(result.Recent, b)
		}
		bucket := &result.Buckets[min(int((b.TS-result.From)/bucketSeconds), buckets-1)]
		switch b.Status {
		case beatDown:
			bucket.DownCount++
			down++
		case beatPending:
			bucket.Pending++
		case beatUp:
			latencies = append(latencies, b.LatencyMS)
			sum += b.LatencyMS
			bucket.latencySum += b.LatencyMS
			bucket.count++
			if bucket.MaxLatency == nil || b.LatencyMS > *bucket.MaxLatency {
				bucket.MaxLatency = &b.LatencyMS
			}
		}
	}
	for i := range result.Buckets {
		b := &result.Buckets[i]
		if b.count > 0 {
			b.AvgLatency = new(float64(b.latencySum) / float64(b.count))
		}
	}
	if total > 0 {
		result.Availability = new(float64(total-down) / float64(total) * 100)
	}
	if count := len(latencies); count > 0 {
		slices.Sort(latencies)
		result.AvgLatency = new(float64(sum) / float64(count))
		result.P95, result.MaxLatency = &latencies[(95*count+99)/100-1], &latencies[count-1]
	}
	return result, rows.Err()
}

func (u *uptimeService) maintain() {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	nextVacuum := time.Now().Add(uptimeDay)
	for {
		select {
		case <-u.server.ctx.Done():
			return
		case now := <-timer.C:
			u.mu.Lock()
			ids := make([]string, 0, len(u.entries))
			for id, entry := range u.entries {
				ids = append(ids, id)
				for minute := range entry.minutes {
					if minute < now.Add(-uptimeDay).Unix()/60 {
						delete(entry.minutes, minute)
					}
				}
			}
			u.mu.Unlock()
			if err := pruneUptime(u.server, ids, now); err != nil && u.server.ctx.Err() == nil {
				log.Printf("master: uptime retention: %v", err)
			}
			if !now.Before(nextVacuum) {
				if _, err := u.server.db.ExecContext(u.server.ctx, "PRAGMA incremental_vacuum(200)"); err != nil && u.server.ctx.Err() == nil {
					log.Printf("master: uptime incremental vacuum: %v", err)
				}
				nextVacuum = now.Add(uptimeDay)
			}
			timer.Reset(10 * time.Minute)
		}
	}
}

func pruneUptime(s *Server, ids []string, now time.Time) error {
	cutoff := now.Add(-uptimeDay).Unix()
	for _, id := range ids {
		for {
			removed, err := s.db.ExecContext(s.ctx, `DELETE FROM uptime_beats WHERE monitor_id=? AND ts IN
				(SELECT ts FROM uptime_beats WHERE monitor_id=? AND ts<? ORDER BY ts LIMIT 1000)`, id, id, cutoff)
			if err != nil {
				return err
			}
			count, err := removed.RowsAffected()
			if err != nil {
				return err
			}
			if count < 1000 {
				break
			}
		}
	}
	_, err := s.db.ExecContext(s.ctx, "DELETE FROM uptime_incidents WHERE resolved_at>0 AND started_at<?", now.Add(-7*uptimeDay).Unix())
	return err
}
