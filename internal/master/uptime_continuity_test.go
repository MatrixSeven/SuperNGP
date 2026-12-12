package master

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// Run probes and deliveries explicitly so the failure/recovery interleavings
// are deterministic, including across a restart of the same SQLite store.
func continuityServer(t *testing.T, dir string) *Server {
	t.Helper()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{db: db, ctx: ctx, cancel: cancel, deliveryWake: make(chan struct{}, 1)}
	t.Cleanup(func() { cancel(); s.wg.Wait(); db.Close() })
	s.uptime, err = newUptimeService(s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func continuityChannel(t *testing.T, s *Server, name, url string) notificationChannel {
	t.Helper()
	c := legacyNotificationChannel("webhook", url, true)
	c.ID = name
	if err := put(s.db, notificationChannelKind, name, c); err != nil {
		t.Fatal(err)
	}
	return c
}
func continuityMonitor(t *testing.T, s *Server, channels ...string) *uptimeEntry {
	t.Helper()
	cfg := defaultUptimeConfig()
	cfg.Name, cfg.URL, cfg.Retries, cfg.ResendMinutes, cfg.ChannelIDs = "sample", "https://sample.test", 0, 30, channels
	e := &uptimeEntry{monitor: uptimeMonitor{ID: id(), uptimeConfig: cfg}, minutes: map[int64]uptimeMinute{}}
	s.uptime.entries[e.monitor.ID] = e
	return e
}
func continuityRecord(t *testing.T, s *Server, e *uptimeEntry, ts int64, status int) {
	t.Helper()
	if _, err := s.uptime.record(e, uptimeResult{uptimeBeat: uptimeBeat{TS: ts, Status: status}}); err != nil {
		t.Fatal(err)
	}
}
func continuityDeliver(t *testing.T, s *Server, count int, delta time.Duration) {
	t.Helper()
	now := time.Now().Add(delta)
	jobs, err := s.dueNotifications(now, "", nil, 8)
	if err != nil || len(jobs) != count {
		t.Fatalf("jobs=%+v, want %d err=%v", jobs, count, err)
	}
	for _, job := range jobs {
		if done, err := s.deliverNotification(now, job.id); !done || err != nil {
			t.Fatalf("delivery done=%v err=%v", done, err)
		}
	}
}
func TestUptimeRecoverySupersedesFaultRetries(t *testing.T) {
	dir := t.TempDir()
	s := continuityServer(t, dir)
	delivery := make(chan string, 16)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alertEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		delivery <- r.URL.Path + ":" + event.Type
		if len(delivery) == 1 {
			w.WriteHeader(503)
		}
	}))
	defer hook.Close()
	continuityChannel(t, s, "a", hook.URL+"/a")
	continuityChannel(t, s, "b", hook.URL+"/b")
	e := continuityMonitor(t, s, "a", "b")
	now := time.Now().Unix() - 2500
	continuityRecord(t, s, e, now, beatDown)
	incident := e.monitor.IncidentID
	continuityDeliver(t, s, 2, 0)
	continuityRecord(t, s, e, now+1800, beatDown)
	// Channel A is waiting for its first retry and cannot send a reminder first.
	continuityDeliver(t, s, 1, 0)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = continuityServer(t, dir)
	e = s.uptime.entries[e.monitor.ID]
	continuityRecord(t, s, e, now+1810, beatUp)
	continuityDeliver(t, s, 2, 0)
	continuityDeliver(t, s, 0, time.Hour)
	want := []string{"/a:uptime_down", "/b:uptime_down", "/b:uptime_reminder", "/a:uptime_recovered", "/b:uptime_recovered"}
	var sent []string
	for len(delivery) > 0 {
		sent = append(sent, <-delivery)
	}
	if !slices.Equal(sent, want) {
		t.Fatalf("sent %v", sent)
	}
	resp, err := s.notificationDeliveries(nil, httptest.NewRequest("GET", "/api/deliveries?state=cancelled", nil))
	if err != nil {
		t.Fatal(err)
	}
	receipts := resp.([]deliveryReceipt)
	if len(receipts) != 2 {
		t.Fatal(receipts)
	}
	for _, r := range receipts {
		if r.Channel != "a" || r.IncidentID != incident || r.CanRetry {
			t.Fatal(r)
		}
		req := httptest.NewRequest("POST", "/", nil)
		req.SetPathValue("id", r.ID)
		if _, err := s.retryNotification(nil, req); err == nil {
			t.Fatal("allowed manual stale notification")
		}
	}
	continuityRecord(t, s, e, now+1850, beatDown)
	if e.monitor.IncidentID == incident {
		t.Fatal("incident ID reused")
	}
	continuityDeliver(t, s, 2, 0)
}

func TestUptimeRecoveryDuringDelivery(t *testing.T) {
	for _, code := range []int{200, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			s := continuityServer(t, t.TempDir())
			entered, release := make(chan struct{}), make(chan struct{})
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
				w.WriteHeader(code)
			}))
			defer hook.Close()
			defer close(release)
			continuityChannel(t, s, "a", hook.URL)
			e := continuityMonitor(t, s, "a")
			now := time.Now().Unix() - 5
			continuityRecord(t, s, e, now, beatDown)
			jobs, err := s.dueNotifications(time.Now(), "", nil, 8)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("jobs=%v, err=%v", jobs, err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := s.deliverNotification(time.Now(), jobs[0].id)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("notification not started")
			}
			continuityRecord(t, s, e, now+2, beatUp)
			release <- struct{}{}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			resp, err := s.notificationDeliveries(nil, httptest.NewRequest("GET", "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			receipts := resp.([]deliveryReceipt)
			idx := slices.IndexFunc(receipts, func(r deliveryReceipt) bool { return r.ID == jobs[0].id })
			if idx < 0 || len(receipts) != 2 {
				t.Fatalf("expected original receipt and recovery: %+v", receipts)
			}
			r := receipts[idx]
			if r.Status != code || r.OK != (code == 200) || r.CanRetry || r.NextAttemptAt != nil || r.Attempt != 1 {
				t.Fatalf("wrong in-flight result: %+v", r)
			}
		})
	}
}

func TestUptimeNewTargetStartsFresh(t *testing.T) {
	dir := t.TempDir()
	s := continuityServer(t, dir)
	continuityChannel(t, s, "a", "http://127.0.0.1:1")
	e := continuityMonitor(t, s, "a")
	now := time.Now().Unix() - 15
	continuityRecord(t, s, e, now, beatDown)
	old := e.monitor.IncidentID
	cfg := e.monitor.uptimeConfig
	edit := func() uptimeView {
		t.Helper()
		b, _ := json.Marshal(cfg)
		req := httptest.NewRequest("PUT", "/", bytes.NewReader(b))
		req.SetPathValue("id", e.monitor.ID)
		out, err := s.saveUptime(nil, req)
		if err != nil {
			t.Fatal(err)
		}
		e = s.uptime.entries[e.monitor.ID]
		return out.(uptimeView)
	}
	cfg.Name, cfg.Group, cfg.Interval = "new name", "group", 120
	if v := edit(); v.IncidentID != old || len(v.Beats) != 1 {
		t.Fatalf("metadata reset history: %+v", v)
	}
	cfg.URL = "https://new.test"
	if v := edit(); v.Status != "unknown" || v.IncidentID != "" || len(v.Beats) != 0 || v.Availability != nil || v.LastCheckedAt != 0 {
		t.Fatalf("history inherited: %+v", v)
	}
	continuityDeliver(t, s, 0, time.Hour)
	continuityRecord(t, s, e, now+1, beatUp)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = continuityServer(t, dir)
	e = s.uptime.entries[e.monitor.ID]
	v := e.view(now - 1)
	if v.Availability == nil || *v.Availability != 100 || len(v.Beats) != 1 || v.IncidentID != "" {
		t.Fatalf("stats inherited: %+v", v)
	}
	continuityRecord(t, s, e, now+2, beatDown)
	if e.monitor.IncidentID == "" || e.monitor.IncidentID == old {
		t.Fatal("new fault inherited incident")
	}
	cfg.Type, cfg.Host, cfg.Port = "tcp", "demo.test", 443
	if v := edit(); v.Status != "unknown" {
		t.Fatal(v)
	}
	continuityRecord(t, s, e, now+3, beatDown)
	cfg.Port = 8443
	if v := edit(); v.Status != "unknown" {
		t.Fatal(v)
	}
	cfg.Type, cfg.RecordType = "dns", "A"
	edit()
	continuityRecord(t, s, e, now+4, beatDown)
	cfg.RecordType = "AAAA"
	if v := edit(); v.Status != "unknown" {
		t.Fatal(v)
	}
	continuityRecord(t, s, e, now+5, beatDown)
	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"paused":true}`))
	req.SetPathValue("id", e.monitor.ID)
	if _, err := s.pauseUptime(nil, req); err != nil {
		t.Fatal(err)
	}
	continuityDeliver(t, s, 0, time.Hour)
}

func TestNotificationSlowChannelDoesNotBlockOthers(t *testing.T) {
	s := continuityServer(t, t.TempDir())
	release := make(chan struct{})
	started := make(chan struct{}, 32)
	completed := make(chan struct{}, 32)
	var running, peak atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			n := running.Add(1)
			defer running.Add(-1)
			for prev := peak.Load(); prev < n && !peak.CompareAndSwap(prev, n); prev = peak.Load() {
			}
			started <- struct{}{}
			<-release
		} else {
			completed <- struct{}{}
		}
	}))
	defer server.Close()
	defer close(release)
	slow := continuityChannel(t, s, "a", server.URL+"/slow")
	fast := continuityChannel(t, s, "b", server.URL+"/fast")
	if err := transaction(s.db, func(tx *sql.Tx) error {
		for range 10 {
			if err := enqueueNotification(tx, alertEvent{ID: id()}, slow, false); err != nil {
				return err
			}
		}
		for range 3 {
			if err := enqueueNotification(tx, alertEvent{ID: id()}, fast, false); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.startNotificationOutbox()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("slow not started")
	}
	for range 3 {
		select {
		case <-completed:
		case <-time.After(3 * time.Second):
			t.Fatal("fast channel blocked")
		}
	}
	if peak.Load() != 1 {
		t.Fatal("concurrent delivery to same channel")
	}
}

func TestNotificationFairChannelSelection(t *testing.T) {
	s := continuityServer(t, t.TempDir())
	for i := range 11 {
		channel := continuityChannel(t, s, fmt.Sprintf("%02d", i), "http://127.0.0.1:1")
		if err := transaction(s.db, func(tx *sql.Tx) error { return enqueueNotification(tx, alertEvent{ID: id()}, channel, false) }); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.dueNotifications(time.Now(), "06", map[string]bool{"07": true}, notificationConcurrency)
	if err != nil || len(jobs) != 8 || jobs[0].channel != "08" || jobs[3].channel != "00" {
		t.Fatalf("jobs %v err %v", jobs, err)
	}
}
