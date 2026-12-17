package worker

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRealBlacklistScopeRealIPAndExistingAccessRules(t *testing.T) {
	r, _ := testRuntime(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer backend.Close()
	const alpha = "one.example.test"
	const beta = "two.example.test"
	const console = "control.example.test"
	const blocked = "192.0.2.241"
	const allowed = "192.0.2.242"
	r.state.BindIP = "127.0.0.73"
	port, tlsPort, separatePort := testPort(t), testPort(t), testPort(t)
	cert := testCert(t, alpha)
	snap := protocol.Snapshot{
		Revision:  1,
		LogPolicy: protocol.LogPolicy{Enabled: true},
		Sites: []protocol.Site{
			{ID: "app", Domains: []string{alpha, beta}, Enabled: true, HTTPPort: port, HTTPSPort: tlsPort, RedirectHTTPS: true,
				CertificateID: cert.ID, IPAccess: &protocol.IPAccess{Mode: "deny", Addresses: []string{"198.51.100.99"}, SourceHeader: "X-Real-IP",
					TrustedProxies: []string{"127.0.0.2"}},
				Routes: []protocol.Route{{Path: "/", Target: backend.URL}, {Path: "/admin/", Target: backend.URL, AccessPolicyID: "allow"}}},
			{ID: "custom", Domains: []string{console, "*.managed.test"}, Enabled: true, HTTPPort: port, DefaultHTTP: true,
				ManagedIngress: &protocol.ManagedIngress{HTTP: "return 204;"}},
			{ID: "unrelated", Domains: []string{"unrelated.test"}, Enabled: true, HTTPPort: separatePort, DefaultHTTP: true,
				ManagedIngress: &protocol.ManagedIngress{HTTP: "return 204;"}},
		},
		Certificates:   []protocol.Certificate{cert},
		AccessPolicies: []protocol.AccessPolicy{{ID: "allow", Name: "已有白名单", Mode: "allow_only", Entries: []protocol.AccessEntry{{CIDR: "192.0.2.0/24"}}}},
		BlockedSources: []protocol.BlockedSource{
			{ID: "domain", SiteID: "app", Domain: alpha, CIDR: blocked + "/32"},
			{ID: "global", CIDR: "127.0.0.4/32"},
			{ID: "wildcard", SiteID: "custom", Domain: "*.managed.test", CIDR: "127.0.0.3/32"},
		},
		BlacklistExemptHosts: []string{console},
	}
	if err := r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	sampler, err := newSampler(r)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(cert.ChainPEM)) {
		t.Fatal("could not load the test certificate")
	}
	check := func(scheme string, port int, peer, client, host, path string, want int, body string) {
		t.Helper()
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(peer)}}
		h := &http.Client{Timeout: 3 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{
			DialContext: dialer.DialContext, DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: alpha, MinVersion: tls.VersionTLS12},
		}}
		req, err := http.NewRequest("GET", fmt.Sprintf("%s://%s:%d%s", scheme, r.state.BindIP, port, path), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("X-Real-IP", client)
		res, err := h.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		response, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want || body != "" && string(response) != body {
			t.Fatalf("%s %s%s %s (%s) returned %d %q; want %d %q (%v)", scheme, host, path, client, peer, res.StatusCode, response, want, body, err)
		}
	}
	check("http", port, "127.0.0.2", blocked, alpha, "/", 403, "")
	check("http", port, "127.0.0.2", blocked, beta, "/", 308, "")
	check("http", port, "127.0.0.3", blocked, alpha, "/", 308, "")
	check("https", tlsPort, "127.0.0.2", blocked, alpha, "/admin/", 403, "")
	check("https", tlsPort, "127.0.0.2", allowed, alpha, "/admin/", 204, "")
	check("https", tlsPort, "127.0.0.2", blocked, beta, "/admin/", 204, "")
	check("http", port, "127.0.0.4", "", "unlisted.test", "/", 403, "")
	check("http", port, "127.0.0.4", "", console, "/", 204, "")
	check("http", separatePort, "127.0.0.4", "", console, "/", 403, "")
	check("http", port, "127.0.0.3", "", "wild.managed.test", "/", 403, "")
	check("http", port, "127.0.0.3", "", "unlisted.test", "/", 204, "")
	page := r.query(protocol.LogQuery{Page: true, Kind: "access", Limit: 10, Blocked: true})
	if page.Error != "" || len(page.Entries) != 5 {
		t.Fatalf("expected five real Nginx blacklist logs, got %+v", page)
	}
	metrics, err := sampler.collect(r)
	if err != nil {
		t.Fatal(err)
	}
	if hits := metrics.BlocklistHits; hits["domain"] != 2 || hits["global"] != 2 || hits["wildcard"] != 1 {
		t.Fatalf("unexpected blacklist hit counts: %+v", hits)
	}
	// Render the real HTTP-01 listener, then remap port 80 for the
	// unprivileged test process while retaining Nginx's location processing.
	snap.Revision++
	snap.Sites[0].HTTPPort = 80
	snap.Sites[0].Protection = &protocol.Protection{
		Maintenance: &protocol.Maintenance{},
		Blocks:      []protocol.MatchRule{{Field: "path", Match: "prefix", Value: "/.well-known/"}},
	}
	snap.Challenges = []protocol.Challenge{{Domain: alpha, Token: "Valid_Test", KeyAuthorization: "Valid_Test.challenge"}}
	const fixture = "blacklist-http01"
	dir := filepath.Join(r.Dir, "revisions", fixture)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeSnapshot(snap, dir, r.state.Port, r.state.Instance, r.stub, r.local()); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "nginx.conf")
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	acmePort := testPort(t)
	from := "listen " + r.state.BindIP + ":80"
	to := fmt.Sprintf("listen %s:%d", r.state.BindIP, acmePort)
	remapped := strings.NewReplacer(from+";", to+";", from+" default_server;", to+" default_server;").Replace(string(raw))
	if err := os.WriteFile(config, []byte(remapped), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.invoke(config, "-t"); err != nil {
		t.Fatal(err)
	}
	if err := r.activate(fixture, snap.Revision); err != nil {
		t.Fatal(err)
	}
	check("http", acmePort, "127.0.0.2", blocked, alpha, "/.well-known/acme-challenge/Valid_Test", 200, "Valid_Test.challenge")
	check("http", acmePort, "127.0.0.2", blocked, alpha, "/.well-known/acme-challenge/valid_test", 403, "")
	check("http", acmePort, "127.0.0.2", allowed, beta, "/.well-known/acme-challenge/Valid_Test", 403, "")
	check("http", acmePort, "127.0.0.2", allowed, alpha, "/.well-known/acme-challenge/valid_test", 403, "")
}
