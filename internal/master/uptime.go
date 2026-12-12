package master

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math/bits"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const uptimeKind = "uptime_monitor"
const (
	beatDown = iota
	beatUp
	beatPending
)

const uptimeDay = 24 * time.Hour

type uptimeBeat struct {
	TS        int64  `json:"ts"`
	Status    int    `json:"status"`
	LatencyMS int    `json:"latencyMs"`
	Code      int    `json:"code"`
	Msg       string `json:"msg,omitempty"`
}

type uptimeResult struct {
	uptimeBeat
	CertExpiresAt int64 `json:"certExpiresAt,omitempty"`
}

type uptimeMonitor struct {
	uptimeConfig
	ID            string `json:"id"`
	Status        string `json:"status"`
	Paused        bool   `json:"paused"`
	Failures      int    `json:"failures"`
	LastLatencyMS int    `json:"lastLatencyMs"`
	LastCheckedAt int64  `json:"lastCheckedAt,omitempty"`
	CertExpiresAt int64  `json:"certExpiresAt,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	IncidentID    string `json:"incidentId,omitempty"`
	DownSince     int64  `json:"downSince,omitempty"`
	LastAlertAt   int64  `json:"lastAlertAt,omitempty"`
}

type uptimeCount struct{ good, total int }
type uptimeMinute struct{ good, total uint64 }

type uptimeEntry struct {
	monitor uptimeMonitor
	ring    [60]uptimeBeat
	head    int
	length  int
	minutes map[int64]uptimeMinute
	next    time.Time
	flight  *uptimeFlight
}

func (e *uptimeEntry) append(b uptimeBeat) {
	e.ring[e.head] = b
	e.head = (e.head + 1) % len(e.ring)
	e.length = min(e.length+1, len(e.ring))
}

func (e *uptimeEntry) beats(after int64) []uptimeBeat {
	result := make([]uptimeBeat, 0, e.length)
	for i := e.length; i > 0; i-- {
		b := e.ring[(e.head+len(e.ring)-i)%len(e.ring)]
		if b.TS >= after {
			result = append(result, b)
		}
	}
	return result
}

func (e *uptimeEntry) count(after int64) uptimeCount {
	var result uptimeCount
	for minute, count := range e.minutes {
		if minute >= after/60 {
			mask := ^uint64(0)
			if minute == after/60 {
				mask <<= after % 60
			}
			result.good += bits.OnesCount64(count.good & mask)
			result.total += bits.OnesCount64(count.total & mask)
		}
	}
	return result
}

type uptimeView struct {
	uptimeMonitor
	HeadersConfigured bool         `json:"headersConfigured"`
	Availability      *float64     `json:"availability,omitempty"`
	Beats             []uptimeBeat `json:"beats"`
}

type uptimeFlight struct {
	monitor uptimeMonitor
	done    chan struct{}
	cancel  context.CancelFunc
	result  uptimeResult
	err     error
	ctx     context.Context
}

type uptimeService struct {
	server            *Server
	mu                sync.Mutex
	entries           map[string]*uptimeEntry
	jobs              chan *uptimeFlight
	transport         *http.Transport
	insecureTransport *http.Transport
}

func newUptimeService(s *Server) (*uptimeService, error) {
	service := &uptimeService{server: s, entries: map[string]*uptimeEntry{}, jobs: make(chan *uptimeFlight),
		transport: newUptimeTransport(false), insecureTransport: newUptimeTransport(true)}
	monitors, err := list[uptimeMonitor](s.db, uptimeKind)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, monitor := range monitors {
		e := &uptimeEntry{monitor: monitor, next: jitteredUptime(now, monitor.Interval), minutes: map[int64]uptimeMinute{}}
		if err := e.warm(s.db, now.Add(-uptimeDay).Unix()); err != nil {
			return nil, err
		}
		service.entries[monitor.ID] = e
	}
	return service, nil
}

func jitteredUptime(now time.Time, interval int) time.Time {
	return now.Add(rand.N(time.Duration(max(interval, 1)) * time.Second))
}

func (u *uptimeService) start() {
	s := u.server
	for range 32 {
		s.wg.Go(func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case flight := <-u.jobs:
					res := probeUptime(flight.ctx, flight.monitor.uptimeConfig, u.transport, u.insecureTransport)
					u.finish(flight, res)
				}
			}
		})
	}
	s.wg.Go(func() {
		defer u.transport.CloseIdleConnections()
		defer u.insecureTransport.CloseIdleConnections()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-tick.C:
				u.mu.Lock()
				for _, entry := range u.entries {
					if !entry.monitor.Paused && entry.flight == nil && !entry.next.After(now) {
						if u.schedule(entry) == nil {
							break
						}
					}
				}
				u.mu.Unlock()
			}
		}
	})
	s.wg.Go(u.maintain)
}

// Caller holds mu. An unbuffered queue keeps the global cap at 32 actual probes.
func (u *uptimeService) schedule(e *uptimeEntry) *uptimeFlight {
	ctx, cancel := context.WithCancel(u.server.ctx)
	flight := &uptimeFlight{monitor: e.monitor, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	select {
	case u.jobs <- flight:
		e.flight = flight
		return flight
	default:
		cancel()
		return nil
	}
}

func (u *uptimeService) finish(flight *uptimeFlight, result uptimeResult) {
	defer close(flight.done)
	defer flight.cancel()
	u.mu.Lock()
	defer u.mu.Unlock()
	e := u.entries[flight.monitor.ID]
	if e == nil || e.flight != flight || flight.ctx.Err() != nil {
		flight.err = problem(409, "监控已变更，探测结果已弃用")
		return
	}
	e.flight = nil
	result, err := u.record(e, result)
	flight.result, flight.err = result, err
	delay := e.monitor.Interval
	if e.monitor.Status == "pending" {
		delay = e.monitor.RetryInterval
	}
	e.next = time.Now().Add(time.Duration(delay) * time.Second)
	if err != nil {
		log.Printf("master: uptime record %s: %v", e.monitor.ID, err)
	}
}

func (u *uptimeService) record(e *uptimeEntry, result uptimeResult) (uptimeResult, error) {
	m := e.monitor
	now := result.TS
	result.Msg = trimUptimeMessage(result.Msg)
	if now <= m.LastCheckedAt && e.length > 0 {
		result.uptimeBeat = e.ring[(e.head+len(e.ring)-1)%len(e.ring)]
		result.CertExpiresAt = m.CertExpiresAt
		return result, nil
	}
	var kind, incidentID string
	downSince := m.DownSince
	if result.Status == beatUp {
		if m.Status == "down" {
			kind, incidentID = "uptime_recovered", m.IncidentID
			m.IncidentID, m.DownSince, m.LastAlertAt = "", 0, 0
		}
		m.Status, m.Failures = "up", 0
	} else if m.Status == "down" {
		if m.ResendMinutes > 0 && now-m.LastAlertAt >= int64(m.ResendMinutes*60) {
			kind, incidentID, m.LastAlertAt = "uptime_reminder", m.IncidentID, now
		}
	} else {
		m.Failures++
		if m.Failures <= m.Retries {
			m.Status, result.Status = "pending", beatPending
		} else {
			m.Status, m.IncidentID, m.DownSince, m.LastAlertAt = "down", id(), now, now
			kind, incidentID, downSince = "uptime_down", m.IncidentID, now
		}
	}
	m.LastCheckedAt, m.LastLatencyMS, m.LastError = now, result.LatencyMS, result.Msg
	if result.CertExpiresAt > 0 {
		m.CertExpiresAt = result.CertExpiresAt
	}
	err := transaction(u.server.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO uptime_beats(monitor_id,ts,status,latency_ms,code,msg) VALUES(?,?,?,?,?,?)",
			m.ID, now, result.Status, result.LatencyMS, result.Code, result.Msg); err != nil {
			return err
		}
		if err := put(tx, uptimeKind, m.ID, m); err != nil {
			return err
		}
		if kind == "" {
			return nil
		}
		if kind == "uptime_recovered" {
			if err := cancelUptimeReminders(tx, m.ID); err != nil {
				return err
			}
		}
		if err := updateUptimeIncident(tx, kind, incidentID, m.ID, now, result.Msg); err != nil {
			return err
		}
		event := uptimeAlert(m, result, kind, incidentID, downSince)
		return queueAlertEvent(tx, event, "", m.ChannelIDs, false)
	})
	if err != nil {
		return result, err
	}
	e.monitor = m
	e.append(result.uptimeBeat)
	count := e.minutes[now/60]
	bit := uint64(1) << (now % 60)
	count.total |= bit
	if result.Status != beatDown {
		count.good |= bit
	}
	e.minutes[now/60] = count
	if kind != "" {
		u.server.wakeNotifications()
	}
	return result, nil
}

func trimUptimeMessage(msg string) string {
	msg = strings.ToValidUTF8(strings.Join(strings.Fields(msg), " "), "")
	for len(msg) > 120 {
		index := 120
		for msg[index]&0xc0 == 0x80 {
			index--
		}
		msg = msg[:index]
	}
	return msg
}

func (s *Server) uptimeRoutes() {
	s.route("GET /api/uptime/monitors", true, s.listUptime)
	s.route("POST /api/uptime/monitors", true, s.saveUptime)
	s.route("PUT /api/uptime/monitors/{id}", true, s.saveUptime)
	s.route("DELETE /api/uptime/monitors/{id}", true, s.deleteUptime)
	s.route("POST /api/uptime/monitors/{id}/pause", true, s.pauseUptime)
	s.route("POST /api/uptime/monitors/{id}/check", true, s.checkUptime)
	s.route("GET /api/uptime/monitors/{id}/history", true, s.uptimeHistory)
	s.route("POST /api/uptime/monitors/import-services", true, s.importUptime)
}

func (s *Server) listUptime(w http.ResponseWriter, r *http.Request) (any, error) {
	u := s.uptime
	now := time.Now().Add(-uptimeDay).Unix()
	u.mu.Lock()
	rows := make([]uptimeView, 0, len(u.entries))
	for _, e := range u.entries {
		rows = append(rows, e.view(now))
	}
	u.mu.Unlock()
	slices.SortFunc(rows, func(a, b uptimeView) int { return strings.Compare(a.ID, b.ID) })
	return conditionalJSON(w, r, rows)
}

func (e *uptimeEntry) view(after int64) uptimeView {
	copy := e.monitor
	view := uptimeView{uptimeMonitor: copy, HeadersConfigured: len(copy.Headers) > 0, Beats: e.beats(after)}
	view.Headers = nil
	if view.Paused {
		view.Status = "paused"
	}
	if view.ChannelIDs == nil {
		view.ChannelIDs = []string{}
	}
	if count := e.count(after); count.total > 0 {
		availability := float64(count.good) / float64(count.total) * 100
		view.Availability = &availability
	}
	return view
}

func (s *Server) saveUptime(_ http.ResponseWriter, r *http.Request) (any, error) {
	u := s.uptime
	monitorID := r.PathValue("id")
	in := struct {
		uptimeConfig
		CopyFrom string `json:"copyFrom"`
	}{uptimeConfig: defaultUptimeConfig()}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	config := in.uptimeConfig
	u.mu.Lock()
	defer u.mu.Unlock()
	entry := u.entries[monitorID]
	if monitorID != "" && entry == nil {
		return nil, sql.ErrNoRows
	}
	creating := entry == nil
	if creating {
		entry = &uptimeEntry{monitor: uptimeMonitor{ID: id(), Status: "unknown"}, minutes: map[int64]uptimeMinute{}}
		if in.CopyFrom != "" {
			source := u.entries[in.CopyFrom]
			if source == nil {
				return nil, problem(404, "源监控已不存在")
			}
			if config.Type == source.monitor.Type && config.Headers == nil {
				config.Headers = source.monitor.Headers
			}
		}
	} else if config.Type == entry.monitor.Type && config.Headers == nil {
		config.Headers = entry.monitor.Headers
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	monitor := entry.monitor
	targetChanged := !creating && !sameProbeTarget(monitor.uptimeConfig, config)
	if targetChanged {
		monitor = uptimeMonitor{ID: monitor.ID, Paused: monitor.Paused, Status: "unknown"}
	}
	monitor.uptimeConfig = config
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := validateUptimeAssociation(tx, &monitor.uptimeConfig); err != nil {
			return err
		}
		if err := setUptimeChannels(tx, &monitor.uptimeConfig, creating); err != nil {
			return err
		}
		if targetChanged {
			if err := resetUptimeHistory(tx, monitor.ID); err != nil {
				return err
			}
		}
		return put(tx, uptimeKind, monitor.ID, monitor)
	})
	if err != nil {
		return nil, err
	}
	entry.invalidateFlight()
	if targetChanged {
		entry = &uptimeEntry{minutes: map[int64]uptimeMinute{}}
	}
	entry.monitor, entry.next = monitor, time.Now()
	u.entries[monitor.ID] = entry
	if !monitor.Paused {
		u.schedule(entry)
	}
	return entry.view(time.Now().Add(-uptimeDay).Unix()), nil
}

func (e *uptimeEntry) invalidateFlight() {
	if e.flight != nil {
		e.flight.cancel()
		e.flight = nil
	}
}

func (s *Server) deleteUptime(_ http.ResponseWriter, r *http.Request) (any, error) {
	u := s.uptime
	u.mu.Lock()
	defer u.mu.Unlock()
	id := r.PathValue("id")
	entry := u.entries[id]
	if entry == nil {
		return nil, sql.ErrNoRows
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := resetUptimeHistory(tx, id); err != nil {
			return err
		}
		return remove(tx, uptimeKind, id)
	})
	if err == nil {
		entry.invalidateFlight()
		delete(u.entries, id)
	}
	return ok(), err
}

func (s *Server) pauseUptime(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct{ Paused *bool }
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if in.Paused == nil {
		return nil, problem(400, "请指定暂停或恢复")
	}
	u := s.uptime
	u.mu.Lock()
	defer u.mu.Unlock()
	entry := u.entries[r.PathValue("id")]
	if entry == nil {
		return nil, sql.ErrNoRows
	}
	if entry.monitor.Paused != *in.Paused {
		m := entry.monitor
		m.Paused = *in.Paused
		if m.Status == "pending" && m.Paused {
			m.Status, m.Failures = "unknown", 0
		}
		if err := transaction(s.db, func(tx *sql.Tx) error {
			if m.Paused {
				if err := cancelUptimeReminders(tx, m.ID); err != nil {
					return err
				}
			}
			return put(tx, uptimeKind, m.ID, m)
		}); err != nil {
			return nil, err
		}
		entry.invalidateFlight()
		entry.monitor, entry.next = m, time.Now()
		if !m.Paused {
			u.schedule(entry)
		}
	}
	return entry.view(time.Now().Add(-uptimeDay).Unix()), nil
}

func cancelUptimeReminders(tx *sql.Tx, monitorID string) error {
	_, err := tx.Exec(`DELETE FROM notification_outbox WHERE json_extract(body,'$.event.type')='uptime_reminder'
		AND json_extract(body,'$.event.resourceId')=?`, monitorID)
	return err
}

func sameProbeTarget(a, b uptimeConfig) bool {
	if a.Type != b.Type {
		return false
	}
	switch a.Type {
	case "tcp":
		return a.Host == b.Host && a.Port == b.Port
	case "dns":
		return a.Host == b.Host && a.RecordType == b.RecordType && a.Resolver == b.Resolver && a.Expected == b.Expected
	case "keyword":
		if a.Keyword != b.Keyword || a.KeywordAbsent != b.KeywordAbsent {
			return false
		}
	}
	return a.URL == b.URL && a.Method == b.Method
}

// Leave the immutable notices and delivery receipts for audit. Probe history
// belongs to the old endpoint and must not warm the new monitor on restart.
func resetUptimeHistory(tx *sql.Tx, id string) error {
	if _, err := tx.Exec("DELETE FROM notification_outbox WHERE json_extract(body,'$.event.resource')='monitor' AND json_extract(body,'$.event.resourceId')=?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM uptime_beats WHERE monitor_id=?", id); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM uptime_incidents WHERE monitor_id=?", id)
	return err
}

func (s *Server) checkUptime(_ http.ResponseWriter, r *http.Request) (any, error) {
	u := s.uptime
	u.mu.Lock()
	e := u.entries[r.PathValue("id")]
	if e == nil || e.monitor.Paused {
		u.mu.Unlock()
		if e == nil {
			return nil, sql.ErrNoRows
		}
		return nil, problem(409, "监控已暂停，请先恢复")
	}
	flight := e.flight
	if flight == nil {
		flight = u.schedule(e)
	}
	u.mu.Unlock()
	if flight == nil {
		return nil, problem(429, "探测队列繁忙，请稍后重试")
	}
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-s.ctx.Done():
		return nil, errors.New("Master 正在关闭")
	case <-flight.done:
		return flight.result, flight.err
	}
}
