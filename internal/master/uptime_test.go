package master

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestUptimeProbeProtocols(t *testing.T) {
	ctx := context.Background()
	transport, insecure := newUptimeTransport(false), newUptimeTransport(true)
	defer transport.CloseIdleConnections()
	defer insecure.CloseIdleConnections()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Private") != "" {
			t.Error("probe credentials passed to redirected origin")
		}
		fmt.Fprint(w, "healthy")
	}))
	defer other.Close()
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusMovedPermanently)
		case "/long":
			fmt.Fprint(w, strings.Repeat("a", 64<<10)+"healthy")
		default:
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture" {
				t.Error("custom method or header was not sent")
			}
			fmt.Fprint(w, "healthy")
		}
	}))
	defer endpoint.Close()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	host, port, _ := net.SplitHostPort(tcp.Addr().String())
	tcpPort, _ := strconv.Atoi(port)
	packet, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dnsServer := &dns.Server{PacketConn: packet, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		reply := new(dns.Msg)
		reply.SetReply(r)
		records := map[uint16]string{dns.TypeA: "A 192.0.2.1", dns.TypeAAAA: "AAAA 2001:db8::1", dns.TypeCNAME: "CNAME origin.example.", dns.TypeTXT: `TXT "status=ready"`}
		record, _ := dns.NewRR(r.Question[0].Name + " 60 IN " + records[r.Question[0].Qtype])
		reply.Answer = []dns.RR{record}
		_ = w.WriteMsg(reply)
	})}
	go dnsServer.ActivateAndServe()
	t.Cleanup(func() { _ = dnsServer.Shutdown(); _ = packet.Close() })

	httpConfig := defaultUptimeConfig()
	httpConfig.Name, httpConfig.URL, httpConfig.Method, httpConfig.IgnoreTLS = "test", endpoint.URL, "POST", true
	httpConfig.Headers = map[string]string{"Authorization": "Bearer fixture", "X-Private": "fixture"}
	httpConfig.Type, httpConfig.Keyword = "keyword", "healthy"
	tests := []struct {
		name   string
		config uptimeConfig
		alter  func(*uptimeConfig)
		up     bool
		code   int
	}{
		{"TLS and keyword", httpConfig, nil, true, 200},
		{"TLS verification enforced", httpConfig, func(c *uptimeConfig) { c.IgnoreTLS = false }, false, 0},
		{"keyword absent", httpConfig, func(c *uptimeConfig) { c.KeywordAbsent = true }, false, 200},
		{"64 KiB search limit", httpConfig, func(c *uptimeConfig) { c.URL += "/long" }, false, 200},
		{"follow redirect", httpConfig, func(c *uptimeConfig) { c.URL += "/redirect" }, true, 200},
		{"expected redirect", httpConfig, func(c *uptimeConfig) {
			c.URL += "/redirect"
			c.FollowRedirect = false
			c.Type = "http"
			c.StatusCodes = "200,301,401"
		}, true, 301},
		{"TCP", defaultUptimeConfig(), func(c *uptimeConfig) { c.Name = "TCP"; c.Type = "tcp"; c.Host = host; c.Port = tcpPort }, true, 0},
	}
	for _, item := range []struct {
		record, expected string
		up               bool
	}{
		{"A", "192.0.2.1", true}, {"AAAA", "2001:0db8::1", true}, {"CNAME", "origin.example", true},
		{"TXT", "ready", true}, {"TXT", "error", false},
	} {
		cfg := defaultUptimeConfig()
		cfg.Name, cfg.Type, cfg.Host, cfg.RecordType, cfg.Resolver, cfg.Expected = "dns", "dns", "fixture.test", item.record, packet.LocalAddr().String(), item.expected
		tests = append(tests, struct {
			name   string
			config uptimeConfig
			alter  func(*uptimeConfig)
			up     bool
			code   int
		}{"DNS " + item.record + " " + item.expected, cfg, nil, item.up, 0})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := test.config
			if test.alter != nil {
				test.alter(&c)
			}
			if err := c.validate(); err != nil {
				t.Fatal(err)
			}
			result := probeUptime(ctx, c, transport, insecure)
			if (result.Status == beatUp) != test.up || result.Code != test.code {
				t.Fatalf("unexpected probe result %+v", result)
			}
			if test.code == 200 && test.name == "TLS and keyword" && result.CertExpiresAt == 0 {
				t.Fatal("missing certificate expiry")
			}
		})
	}
}

func TestUptimeConfirmationRecoveryAndRetention(t *testing.T) {
	f := newFixture(t)
	base := defaultUptimeConfig()
	base.Name, base.ResendMinutes = "Fixture monitor", 30
	u := f.core.uptime
	now := time.Now().Unix()
	m := uptimeMonitor{uptimeConfig: base, ID: id(), Status: "unknown"}
	e := &uptimeEntry{monitor: m, minutes: map[int64]uptimeMinute{}, next: time.Now().Add(time.Hour)}
	u.mu.Lock()
	u.entries[m.ID] = e
	u.mu.Unlock()
	run := func(ts int64, status int, want string) {
		t.Helper()
		u.mu.Lock()
		defer u.mu.Unlock()
		result := uptimeResult{uptimeBeat: uptimeBeat{TS: ts, Status: status}}
		if status == beatUp {
			result.LatencyMS = 10
		} else {
			result.Msg = "timeout"
		}
		if _, err := u.record(e, result); err != nil {
			t.Fatal(err)
		}
		if e.monitor.Status != want {
			t.Fatalf("wanted %s, got %+v", want, e.monitor)
		}
	}
	run(now-2000, beatUp, "up")
	run(now-1990, beatDown, "pending")
	run(now-1980, beatUp, "up")
	run(now-1970, beatDown, "pending")
	run(now-1960, beatDown, "pending")
	var events []alertEvent
	f.call("GET", "/api/events", nil, 200, "", &events)
	if len(events) != 0 {
		t.Fatalf("pending checks raised alerts: %v", events)
	}
	run(now-1950, beatDown, "down")
	run(now-1700, beatDown, "down")
	run(now-140, beatDown, "down")
	run(now-130, beatUp, "up")
	f.call("GET", "/api/events", nil, 200, "", &events)
	if len(events) != 3 || events[0].Type != "uptime_recovered" || events[1].Type != "uptime_reminder" ||
		events[2].Type != "uptime_down" || events[0].DowntimeSeconds != 1820 || events[2].IncidentID != events[0].IncidentID {
		t.Fatalf("unexpected alert transitions: %+v", events)
	}
	path := "/api/uptime/monitors"
	var history uptimeHistoryView
	f.call("GET", path+"/"+m.ID+"/history", nil, 200, "", &history)
	if len(history.Incidents) != 1 || history.Incidents[0].ResolvedAt != now-130 || len(history.Recent) != 9 ||
		len(history.Buckets) != 180 || history.P95 == nil || *history.P95 != 10 {
		t.Fatalf("unexpected history summary (incidents=%v beats=%d)", history.Incidents, len(history.Recent))
	}
	f.call("POST", path+"/"+m.ID+"/pause", map[string]bool{"paused": true}, 200, "", nil)
	f.call("POST", path+"/"+m.ID+"/check", nil, 409, "", nil)
	resp, err := f.client.Get(f.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	tag := resp.Header.Get("ETag")
	resp.Body.Close()
	if tag == "" {
		t.Fatal("missing monitor ETag")
	}
	req, _ := http.NewRequest("GET", f.server.URL+path, nil)
	req.Header.Set("If-None-Match", tag)
	resp, err = f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 304 {
		t.Fatalf("monitor list status = %d", resp.StatusCode)
	}
	f.call("DELETE", path+"/"+m.ID, nil, 200, "", nil)
	f.call("GET", path+"/"+m.ID+"/history", nil, 404, "", nil)
	for _, table := range []string{"uptime_beats", "uptime_incidents"} {
		var count int
		if err := f.core.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE monitor_id=?", m.ID).Scan(&count); err != nil || count != 0 {
			t.Fatalf("orphaned %s rows=%d err=%v", table, count, err)
		}
	}
}

func TestUptimeStorageStableWithRollingDay(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{db: db, ctx: context.Background()}
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = fmt.Sprintf("%016x", i)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	insert := func(start time.Time, count int) {
		t.Helper()
		if err := transaction(db, func(tx *sql.Tx) error {
			stmt, err := tx.Prepare("INSERT INTO uptime_beats(monitor_id,ts,status,latency_ms,code) VALUES(?,?,1,34,200)")
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, id := range ids {
				for n := range count {
					if _, err := stmt.Exec(id, start.Unix()+int64(n*60)); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint := func() int64 {
		t.Helper()
		if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(dir, "master.db"))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	insert(now.Add(-uptimeDay-time.Minute), 1441)
	if err := pruneUptime(s, ids, now); err != nil {
		t.Fatal(err)
	}
	baseline := checkpoint()
	var firstDay int64
	for i := range 12 {
		insert(now, 240)
		now = now.Add(4 * time.Hour)
		if err := pruneUptime(s, ids, now); err != nil {
			t.Fatal(err)
		}
		if i == 5 || i == 11 {
			var count, stale int
			err := db.QueryRow("SELECT COUNT(*), SUM(ts<?) FROM uptime_beats", now.Add(-uptimeDay).Unix()).Scan(&count, &stale)
			if err != nil || count != 144000 || stale != 0 {
				t.Fatalf("count=%d stale=%d err=%v", count, stale, err)
			}
		}
		if i == 5 {
			firstDay = checkpoint()
		}
	}
	after := checkpoint()
	t.Logf("144,000 rows after 48h of rolling writes: baseline=%d bytes first day=%d bytes second day=%d bytes", baseline, firstDay, after)
	if after >= 10_000_000 || after-firstDay >= 1_000_000 {
		t.Fatalf("unexpected storage growth")
	}
}

func TestUptimeImportJitterDefaultChannelsAndUnbind(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	site := f.site(node.NodeID, "nginx", 8193)
	site.Domains = append(site.Domains, "*.example.test")
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	var channel notificationChannelView
	f.call("POST", "/api/notification-channels", notificationChannel{
		Name: "Default", Type: "webhook", Enabled: true, IsDefault: true,
		Config: map[string]string{"url": "http://127.0.0.1:1"},
	}, 200, "", &channel)
	input := map[string]any{"entries": []map[string]string{
		{"siteId": site.ID, "domain": site.Domains[0]},
		{"siteId": site.ID, "domain": "*.example.test"},
		{"siteId": site.ID, "domain": site.Domains[0]},
	}, "group": "migrated"}
	var result map[string]int
	path := "/api/uptime/monitors"
	f.call("POST", path+"/import-services", input, 200, "", &result)
	if result["created"] != 1 || result["skipped"] != 2 {
		t.Fatalf("unexpected import result: %v", result)
	}
	var rows []uptimeView
	f.call("GET", path, nil, 200, "", &rows)
	if len(rows) != 1 || rows[0].Group != "migrated" || rows[0].URL != "http://nginx.test:8193/" ||
		len(rows[0].ChannelIDs) != 1 || rows[0].ChannelIDs[0] != channel.ID {
		t.Fatalf("unexpected imported monitor: %+v", rows)
	}
	u := f.core.uptime
	u.mu.Lock()
	next := time.Until(u.entries[rows[0].ID].next)
	u.mu.Unlock()
	if next < -time.Second || next >= time.Minute {
		t.Fatalf("unexpected initial offset: %s", next)
	}
	f.call("DELETE", "/api/notification-channels/"+channel.ID, nil, 200, "", nil)
	f.call("GET", path, nil, 200, "", &rows)
	if len(rows[0].ChannelIDs) != 0 {
		t.Fatal("deleted channel remains bound")
	}
}

func TestUptimeProbePoolCapsAt32(t *testing.T) {
	f := newFixture(t)
	u := f.core.uptime
	arrivals := make(chan struct{}, 33)
	release := make(chan struct{})
	var releaseOnce sync.Once
	stop := func() { releaseOnce.Do(func() { close(release) }) }
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrivals <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer probe.Close()
	defer stop()
	base := defaultUptimeConfig()
	base.Name, base.URL = "pool", probe.URL
	enqueue := func(e *uptimeEntry) *uptimeFlight {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.schedule(e)
	}
	newEntry := func() *uptimeEntry {
		return &uptimeEntry{monitor: uptimeMonitor{ID: id(), uptimeConfig: base, Status: "unknown"}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for range 32 {
		entry := newEntry()
		if err := waitUntil(ctx, time.Millisecond, func() (bool, error) {
			return enqueue(entry) != nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for range 32 {
		select {
		case <-arrivals:
		case <-time.After(2 * time.Second):
			t.Fatal("probe did not enter the pool")
		}
	}
	if enqueue(newEntry()) != nil {
		t.Fatal("a 33rd probe exceeded the global concurrency limit")
	}
}

func TestUptimeNewTargetStartsFresh(t *testing.T) {
	f := newFixture(t)
	u := f.core.uptime
	cfg := defaultUptimeConfig()
	cfg.Name, cfg.URL, cfg.Retries = "sample", "https://sample.test", 0
	e := &uptimeEntry{monitor: uptimeMonitor{ID: id(), uptimeConfig: cfg, Paused: true}, minutes: map[int64]uptimeMinute{}}
	u.mu.Lock()
	u.entries[e.monitor.ID] = e
	_, err := u.record(e, uptimeResult{uptimeBeat: uptimeBeat{TS: time.Now().Unix(), Status: beatDown}})
	u.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/uptime/monitors/" + e.monitor.ID
	cfg.Name = "renamed"
	var renamed, changed uptimeView
	f.call("PUT", path, cfg, 200, "", &renamed)
	if renamed.IncidentID == "" || len(renamed.Beats) != 1 {
		t.Fatal("renaming the monitor discarded its history")
	}
	cfg.URL = "https://new.test"
	f.call("PUT", path, cfg, 200, "", &changed)
	if !changed.Paused || changed.IncidentID != "" || len(changed.Beats) != 0 || changed.Availability != nil || changed.LastCheckedAt != 0 {
		t.Fatal("new target inherited the old history or resumed probing")
	}
	var history uptimeHistoryView
	f.call("GET", path+"/history", nil, 200, "", &history)
	if len(history.Incidents) != 0 || len(history.Recent) != 0 {
		t.Fatal("old target still appears in saved history")
	}
}
