package worker

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRealHTTPProtection(t *testing.T) {
	r, _ := testRuntime(t)
	port := testPort(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { fmt.Fprint(w, "ok") }))
	defer backend.Close()
	p := &protocol.Protection{
		Rate:   &protocol.RateLimit{Prefix: "/login", RPS: 1, Observe: true},
		Blocks: []protocol.MatchRule{{Field: "path", Match: "prefix", Value: "/.git"}, {Field: "ua", Match: "contains", Value: "bot.X"}, {Field: "header", Header: "X-Type", Match: "equals", Value: "spider"}},
	}
	site := protocol.Site{ID: "site-1", Enabled: true, HTTPPort: port, Domains: []string{"site.test"}, Routes: []protocol.Route{{Path: "/", Target: backend.URL}}, Protection: p}
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}, LogPolicy: protocol.LogPolicy{Enabled: true}}
	apply := func() {
		t.Helper()
		if err := r.Apply(s); err != nil {
			t.Fatal(err)
		}
		s.Revision++
	}
	apply()
	check := func(path, ua, header string, want int) {
		t.Helper()
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		req.Host = "site.test"
		req.Close = true
		req.Header.Set("User-Agent", ua)
		req.Header.Set("X-Type", header)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s %s got %d, want %d", path, ua, header, res.StatusCode, want)
		}
	}
	check("/.git/config", "", "", 403)
	check("/", "SomeBot.X/2", "", 403)
	check("/", "bot-X", "spiderX", 200)
	check("/", "", "SPIDER", 403)
	check("/login", "", "", 200)
	check("/login", "", "", 200)
	entries := r.query(protocol.LogQuery{Kind: "access", ID: "q", SiteID: "site-1"}).Entries
	var observed, blocked bool
	for _, entry := range entries {
		observed = observed || entry.RateStatus == "REJECTED_DRY_RUN"
		blocked = blocked || entry.Protection == "ua_2"
	}
	if !observed || !blocked {
		t.Fatalf("missing detection in logs %+v", entries)
	}
	p.Rate.Observe = false
	p.Rate.Prefix = "/authenticate"
	apply()
	// A reload can retain the old bucket. Allow it to refill first.
	time.Sleep(time.Second)
	check("/authenticate", "", "", 200)
	check("/authenticate", "", "", 429)
	check("/home", "", "", 200)
	p.Maintenance = &protocol.Maintenance{Message: "维护中 <test> $host", Except: []string{"/status"}}
	apply()
	if body := checkAfterReload(t, port, "site.test", 200, 503); !strings.Contains(body, "&lt;test&gt;") || strings.Contains(body, "site.test") {
		t.Fatalf("maintenance body %s", body)
	}
	check("/status", "", "", 200)
	const data = "127.0.0.1/32 1;\n"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	count := 0
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, data)
	}))
	defer files.Close()
	api := newAPI(identity{Master: files.URL, Token: "test"})
	r.fetchNetwork = func(sha, path string) error { count++; return api.fetchNetwork(t.Context(), sha, path) }
	p.Maintenance = nil
	p.Lists = []protocol.NetworkRef{{ID: "a", Digest: digest}}
	second := site
	second.ID, second.Domains = "second", []string{"second.test"}
	second.Protection = &protocol.Protection{Lists: []protocol.NetworkRef{{ID: "region_a", Digest: digest, Drop: true}}}
	s.Sites = append(s.Sites, second)
	apply()
	checkAfterReload(t, port, "site.test", 503, 403)
	apply()
	config, err := os.ReadFile(filepath.Join(r.Dir, "revisions", r.state.Current, "nginx.conf"))
	if err != nil || count != 1 || strings.Count(string(config), "geo $ngp_geo_") != 1 {
		t.Fatalf("list not shared, downloads=%d err=%v", count, err)
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = "second.test"
	req.Close = true
	if res, err := http.DefaultClient.Do(req); !errors.Is(err, io.EOF) {
		if res != nil {
			res.Body.Close()
		}
		t.Fatalf("444 should close the connection without a response, got %v, %v", res, err)
	}
	p.Lists[0].Digest = strings.Repeat("a", 64)
	if err := r.Apply(s); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("wrong digest error: %v", err)
	}
	check("/", "", "", 403)
}

func TestProtectionGuardrails(t *testing.T) {
	for _, p := range []*protocol.Protection{
		{Rate: &protocol.RateLimit{RPS: -2}},
		{Rate: &protocol.RateLimit{RPS: 12, Prefix: "/;"}},
		{Blocks: []protocol.MatchRule{{Field: "header", Header: "x; return 200", Value: "foo", Match: "contains"}}},
		{Maintenance: &protocol.Maintenance{Except: []string{"/"}}},
		{Lists: []protocol.NetworkRef{{ID: "a", Digest: "../etc"}}},
	} {
		if _, _, err := protectionConfig(protocol.Site{ID: "x", Protection: p}, "/tmp", nil, nil); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}
