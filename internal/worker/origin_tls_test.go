package worker

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func originTestPolicy(s *httptest.Server) *protocol.OriginTLS {
	return &protocol.OriginTLS{ServerName: "example.com",
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))}
}

func TestOriginTLSValidationAndLegacy(t *testing.T) {
	backend := httptest.NewTLSServer(http.NotFoundHandler())
	defer backend.Close()
	policy := originTestPolicy(backend)
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{
		ID: "edge", Enabled: true, HTTPPort: 9000, Domains: []string{"edge.test"},
		Routes: []protocol.Route{{Path: "/", Target: backend.URL}},
	}}}
	dir := t.TempDir()
	config, err := Render(snap, dir, 9001, "instance", false)
	if err != nil || !strings.Contains(config, "proxy_ssl_server_name on;") || strings.Contains(config, "proxy_ssl_verify") {
		t.Fatalf("legacy origin changed: %s %v", config, err)
	}
	route := &snap.Sites[0].Routes[0]
	for _, invalid := range []protocol.OriginTLS{
		{}, {ServerName: "*.example.com"}, {ServerName: "127.0.0.1"}, {ServerName: "example.com;return 200"},
		{ServerName: "example.com", CAPEM: strings.Repeat("x", 128<<10+1)},
		{ServerName: "example.com", CAPEM: policy.CAPEM + testCert(t, "test").KeyPEM},
		{ServerName: "example.com", CAPEM: testCert(t, "example.com").ChainPEM},
	} {
		route.OriginTLS = &invalid
		if _, err := Render(snap, dir, 9001, "instance", false); err == nil {
			t.Fatalf("accepted invalid name or CA %q", invalid.ServerName)
		}
	}
	route.OriginTLS = policy
	route.Target = "http://backend.test"
	if _, err := Render(snap, dir, 9001, "instance", false); err == nil {
		t.Fatal("accepted verification for HTTP")
	}
	route.Target = backend.URL
	if err := writeSnapshot(snap, dir, 9001, "instance", false, localConfig{}); err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(originCAFile(dir, policy))
	if err != nil || string(ca) != policy.CAPEM {
		t.Fatalf("wrong revision CA %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "nginx.conf"))
	if err != nil || !strings.Contains(string(data), "proxy_ssl_verify on;") || strings.Contains(string(data), "BEGIN CERTIFICATE") {
		t.Fatalf("wrong TLS config %v", err)
	}
}

func TestUpstreamProbeTLSAndBoundedHEAD(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.Host != "custom.host" || r.URL.Path != "/hello" || r.TLS.ServerName != "example.com" {
			t.Errorf("unexpected request %s %s %s %s", r.Method, r.Host, r.URL.Path, r.TLS.ServerName)
		}
		calls.Add(1)
		w.Header().Set("Location", "/must-not-follow")
		w.Header().Set("Set-Cookie", "must-not-return")
		w.WriteHeader(302)
	}))
	defer backend.Close()
	p := protocol.UpstreamProbe{ID: "probe", Target: backend.URL + "/hello", Host: "custom.host", OriginTLS: originTestPolicy(backend)}
	run := func(want int) protocol.ProbeStep {
		t.Helper()
		result := probeUpstream(t.Context(), p)
		if result.ID != p.ID || len(result.Steps) != want || strings.Contains(fmt.Sprint(result), "must-not") {
			t.Fatalf("unexpected steps: %+v", result)
		}
		return result.Steps[want-1]
	}
	if s := run(3); s.Stage != "TLS" || s.Failed || calls.Load() != 0 {
		t.Fatalf("TLS only: %+v", s)
	}
	p.Head = true
	if s := run(4); s.Stage != "HTTP" || s.Failed || !strings.Contains(s.Detail, "302") || calls.Load() != 1 {
		t.Fatalf("HEAD: %+v", s)
	}
	p.OriginTLS.ServerName = "other.test"
	for _, disabled := range []bool{false, true} {
		p.OriginTLS.DisableSNI = disabled
		if s := run(3); !s.Failed || !strings.Contains(s.Detail, "期望域名") || calls.Load() != 1 {
			t.Fatalf("hostname mismatch accepted with disableSNI=%v: %+v", disabled, s)
		}
	}
	// With the right hostname but no private test CA, neither SNI mode can
	// accept the test certificate or issue a HEAD request.
	for _, disabled := range []bool{false, true} {
		p.OriginTLS = &protocol.OriginTLS{ServerName: "example.com", DisableSNI: disabled}
		if s := run(3); !s.Failed || s.Stage != "TLS" || calls.Load() != 1 {
			t.Fatalf("untrusted origin accepted with disableSNI=%v: %+v", disabled, s)
		}
	}
	p.OriginTLS = nil
	for _, target := range []string{"ftp://invalid", "https://user@127.0.0.1", "http://169.254.169.254/", "http://100.100.100.200/", "http://0.0.0.0/"} {
		p.Target = target
		if s := run(1); !s.Failed {
			t.Fatalf("unexpected target allowed: %s", target)
		}
	}
}

func TestUpstreamProbeResponseTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, stop := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer stop()
	result := probeUpstream(ctx, protocol.UpstreamProbe{Target: server.URL, Head: true})
	if len(result.Steps) != 3 || !result.Steps[2].Failed || result.Steps[2].Stage != "HTTP" {
		t.Fatalf("did not stop at HTTP timeout: %+v", result)
	}
}

func TestRealOriginTLSDirectAndGroup(t *testing.T) {
	r, _ := testRuntime(t)
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "%s|%s", req.TLS.ServerName, req.Host)
	}))
	defer backend.Close()
	port := testPort(t)
	groupPolicy := originTestPolicy(backend)
	groupPolicy.DisableSNI = true
	bad := originTestPolicy(backend)
	bad.ServerName = "other.test"
	s := protocol.Snapshot{Revision: 1, Upstreams: []protocol.Upstream{{
		ID: "group", Scheme: "https", OriginTLS: groupPolicy, Servers: []protocol.UpstreamServer{{Address: backend.Listener.Addr().String()}},
	}}, Sites: []protocol.Site{{
		ID: "edge", Enabled: true, HTTPPort: port, Domains: []string{"edge.test"},
		Routes: []protocol.Route{
			{Path: "/direct", Target: backend.URL, OriginTLS: originTestPolicy(backend)},
			{Path: "/group", UpstreamID: "group", ProxyHost: "other.host"},
			{Path: "/wrong", Target: backend.URL, OriginTLS: bad},
			{Path: "/legacy", Target: backend.URL},
		},
	}}}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	// The legacy route and the verified route share an implicit upstream.
	// A resumed legacy TLS session must not carry its trust result across.
	for _, tc := range []struct{ path, expected string }{
		{"/legacy", "|edge.test"}, {"/direct", "example.com|edge.test"}, {"/group", "|other.host"},
	} {
		path, expected := tc.path, tc.expected
		if code, body, _ := getSite(t, port, "edge.test", path); code != 200 || body != expected {
			log, _ := os.ReadFile(r.logPath("error"))
			t.Errorf("%s: got %d %s, want 200 %s, error log %s", path, code, body, expected, log)
		}
	}
	if code, _, _ := getSite(t, port, "edge.test", "/wrong"); code != 502 {
		t.Fatalf("expected rejected origin, got %d", code)
	}
}
