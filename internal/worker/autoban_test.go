package worker

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRealAutoBanCountsTrustedClientsAcrossLogPasses(t *testing.T) {
	r, _ := testRuntime(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer upstream.Close()
	port := testPort(t)
	rule := protocol.AutoBanRule{ID: "one", SiteID: "app", Domain: "login.test", Source: "proxy", Path: "/login", Codes: []int{401, 403}, Window: 60, Threshold: 3}
	r.autoBan = &protocol.AutoBanPolicy{Mode: "observe", Rules: []protocol.AutoBanRule{rule}, Exempt: []string{"192.0.2.0/24"}}
	snap := protocol.Snapshot{Revision: 1, LogPolicy: protocol.LogPolicy{Enabled: true},
		Sites: []protocol.Site{{ID: "app", Enabled: true, HTTPPort: port, Domains: []string{"login.test", "elsewhere.test"},
			Routes:   []protocol.Route{{Path: "/", Target: upstream.URL}},
			IPAccess: &protocol.IPAccess{Mode: "deny", Addresses: []string{"203.0.113.55"}, SourceHeader: "X-Real-IP", TrustedProxies: []string{"127.0.0.1"}}}},
		BlockedSources: []protocol.BlockedSource{{ID: "manual", CIDR: "198.51.100.1/32"}}}
	if err := r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	box, err := openMetrics(r)
	if err != nil {
		t.Fatal(err)
	}
	send := func(host, path, client string, status int) {
		t.Helper()
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("X-Real-IP", client)
		req.Header.Set("X-Forwarded-For", "198.51.100.22")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("unexpected response %d", resp.StatusCode)
		}
	}
	const client = "198.51.100.8"
	for range 3 {
		send("login.test", "/login", "198.51.100.1", 403)
		send("login.test", "/login", "192.0.2.1", 401)
		send("login.test", "/login", "", 401)
		send("elsewhere.test", "/login", client, 401)
		send("login.test", "/other", client, 401)
	}
	for i := 0; i < 4; i++ {
		send("login.test", "/login?query=1", client, 401)
		if err := box.capture(r); err != nil {
			t.Fatal(err)
		}
		m := box.first()
		if i == 2 {
			if len(m.AutoBanHits) != 1 || m.AutoBanHits[0].Client != client || m.AutoBanHits[0].RuleID != "one" {
				t.Fatalf("expected one trusted hit: %+v", m)
			}
		} else if len(m.AutoBanHits) != 0 {
			t.Fatalf("pass %d had unexpected triggers %+v", i, m.AutoBanHits)
		}
		if err := box.acknowledge(m.Time); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAutoBanMachineScopesAcrossSites(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	r := &Runtime{autoBan: &protocol.AutoBanPolicy{
		Mode: "observe", SiteProxies: map[string]bool{"app": false, "cdn": true}, ExemptHosts: []string{"console.test"},
		Rules: []protocol.AutoBanRule{
			{ID: "one", SiteID: "app", Domain: "app.test", Source: "direct", Path: "/login", Codes: []int{401}, Threshold: 3, Window: 60},
			{ID: "two", Scope: "nodes", Path: "/", Codes: []int{401}, Threshold: 4, Window: 60},
			{ID: "three", Scope: "global", Path: "/login", Codes: []int{401}, Threshold: 3, Window: 60},
		},
	}}
	r.state.LogPolicy.Enabled = true
	m := &protocol.Metrics{Time: now}
	s := &sampler{}
	c := s.autoBanCounter(r, m)
	const client, proxy = "198.51.100.9", "192.0.2.1"
	send := func(site, host, path, peer string) {
		raw := fmt.Sprintf(`{"time":%q,"client":%q,"peer":%q,"path":%q}`, now.Format(time.RFC3339), client, peer, path)
		c.observe(site, host, 401, []byte(raw))
	}
	send("app", "console.test", "/login", client)
	send("unknown", "other.test", "/login", client)
	send("app", "app.test", "/login", proxy)
	send("cdn", "cdn.test", "/login", client)
	send("app", "app.test", "/.well-known/acme-challenge/token", client)
	if len(s.autoBan) != 0 {
		t.Fatalf("unexpected counters for exempt or untrusted requests: %+v", s.autoBan)
	}
	send("cdn", "cdn.test", "/other", proxy)
	send("app", "app.test", "/login", client)
	send("app", "app.test", "/login", client)
	if len(m.AutoBanHits) != 0 {
		t.Fatal("unexpected early hit")
	}
	// The domain rule reaches its threshold first. The same request must
	// still count towards both machine-wide rules.
	send("app", "app.test", "/login", client)
	if len(m.AutoBanHits) != 3 || m.AutoBanHits[0].RuleID != "one" || m.AutoBanHits[1].RuleID != "two" || m.AutoBanHits[2].RuleID != "three" {
		t.Fatalf("expected one hit per matching rule: %+v", m.AutoBanHits)
	}
}

func TestAutoBanBoundsAndExemptions(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	r := &Runtime{autoBan: &protocol.AutoBanPolicy{Mode: "block", Since: now.Unix() - 100, Rules: []protocol.AutoBanRule{
		{ID: "test", SiteID: "s", Domain: "a.test", Source: "direct", Path: "/", Codes: []int{404}, Threshold: 3, Window: 30},
	}}}
	r.state.LogPolicy.Enabled = true
	m := &protocol.Metrics{Time: now}
	s := &sampler{}
	counter := s.autoBanCounter(r, m)
	send := func(addr, peer, path string, at time.Time) {
		raw := []byte(fmt.Sprintf(`{"time":%q,"client":%q,"peer":%q,"path":%q,"headers":{"X-Real-IP":"198.51.100.11"}}`, at.Format(time.RFC3339), addr, peer, path))
		counter.observe("s", "a.test", 404, raw)
	}
	const ip = "2001:db8::1"
	for range 3 {
		send(ip, ip, "/.well-known/acme-challenge/token", now)
		send(ip, ip, "/login", now.Add(-40*time.Second))
		send(ip, "192.0.2.55", "/login", now)
		send("10.1.2.3", "10.1.2.3", "/login", now)
	}
	if len(s.autoBan) != 0 {
		t.Fatalf("retained exempt clients: %+v", s.autoBan)
	}
	for i := 0; i < protocol.MaxAutoBanHits+5; i++ {
		addr := fmt.Sprintf("2001:db8::%x", i+1)
		for range 3 {
			send(addr, addr, "/login", now)
		}
	}
	if len(m.AutoBanHits) != protocol.MaxAutoBanHits {
		t.Fatalf("report length: %d", len(m.AutoBanHits))
	}
	merged, ok := mergeMetrics(*m, protocol.Metrics{Time: now.Add(time.Second), AutoBanHits: []protocol.AutoBanHit{{RuleID: "second"}}})
	if !ok || len(merged.AutoBanHits) != protocol.MaxAutoBanHits || merged.AutoBanHits[len(merged.AutoBanHits)-1].RuleID != "second" {
		t.Fatalf("missing merged hit")
	}
	m.AutoBanHits = nil
	for i := 0; i < maxAutoBanCounters; i++ {
		s.autoBan[autoBanKey{"test", netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)})}] = autoBanWindow{started: now.Unix(), end: now.Unix() + 30}
	}
	before := len(s.autoBan)
	send("203.0.113.7", "203.0.113.7", "/login", now)
	if len(s.autoBan) != before {
		t.Fatal("new counters must not grow unrestricted")
	}
	m.Time = now.Add(31 * time.Second)
	s.autoBanCounter(r, m)
	if len(s.autoBan) > 0 {
		t.Fatal("expired counters remain")
	}
}
