package worker

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestStaticPathAndRouteValidation(t *testing.T) {
	for _, tc := range []struct {
		path, os string
		valid    bool
	}{
		{"/srv/项目 files/", "linux", true}, {`D:\Public files\dist`, "windows", true}, {"D:/sites/build", "", true},
		{"/", "linux", false}, {"/tmp/../etc", "linux", false}, {`C:\`, "windows", false}, {`\\host\share`, "windows", false}, {`C:\www\NUL.txt`, "windows", false},
		{"/var/www", "windows", false}, {"E:/www", "linux", false}, {`/tmp/$bad`, "linux", false}, {"/tmp/line\nfeed", "linux", false}, {"a/b", "", false},
	} {
		if e := ValidateStaticPath(tc.path, tc.os); (e == nil) != tc.valid {
			t.Errorf("%q (%s) = %v", tc.path, tc.os, e)
		}
	}
	base := protocol.Route{Path: "/files/", Type: "static", StaticPath: "/srv/data"}
	for _, mutate := range []func(*protocol.Route){
		func(r *protocol.Route) { r.Path = "/docs" }, func(r *protocol.Route) { r.Path = "/a/../b/" }, func(r *protocol.Route) { r.Index = "../index.html" }, func(r *protocol.Route) { r.Target = "http://localhost" }, func(r *protocol.Route) { r.WebSocket = true }, func(r *protocol.Route) { r.SSE = true },
	} {
		r := base
		mutate(&r)
		if e := routeBlock(&strings.Builder{}, r, nil, 0, routePolicy{}); e == nil {
			t.Errorf("invalid static route accepted: %+v", r)
		}
	}
	var b strings.Builder
	if err := routeBlock(&b, protocol.Route{Path: "/", Target: "http://server", SSE: true, WebSocket: true}, nil, 0, routePolicy{}); err == nil {
		t.Fatal("mixed WebSocket+SSE accepted")
	}
	if err := routeBlock(&b, protocol.Route{Path: "/", Target: "http://server", SSE: true, TimeoutSeconds: 73}, nil, 0, routePolicy{}); err != nil || !strings.Contains(b.String(), "proxy_read_timeout 73s;") {
		t.Fatal("explicit SSE timeout not preserved", err)
	}
	if !supportsHTTP2("nginx/1.25.1", "--with-http_v2_module") || supportsHTTP2("nginx/1.25.0", "--with-http_v2_module") || supportsHTTP2("nginx/1.30.8", "--with-http_v3_module") {
		t.Fatal("HTTP/2 capability mismatch")
	}
}

func TestRealStaticFilesAndLocalDirectoryRollback(t *testing.T) {
	r, dir := testRuntime(t)
	port := testPort(t)
	root := t.TempDir()
	assets := t.TempDir()
	put := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(root, "index.html", "page")
	put(assets, "entry.html", "app")
	put(assets, "site.css", "body {}")
	put(assets, ".env", "private")
	if err := os.Mkdir(filepath.Join(assets, "list"), 0700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		if err := os.Symlink(filepath.Join(assets, ".env"), filepath.Join(assets, "linked.txt")); err != nil {
			t.Fatal(err)
		}
	}
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "site", Domains: []string{"site.test"}, Enabled: true, HTTPPort: port, Routes: []protocol.Route{{Path: "/", Type: "static", StaticPath: root}, {Path: "/assets/", Type: "static", StaticPath: assets, Index: "entry.html", SPAFallback: true}}}}}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		uri, body, mime string
		status          int
	}{
		{"/", "page", "text/html", 200}, {"/missing", "", "", 404}, {"/assets/", "app", "text/html", 200}, {"/assets/site.css", "body {}", "text/css", 200}, {"/assets/dashboard/42", "app", "text/html", 200}, {"/assets/.env", "", "", 404}, {"/assets/list/", "", "", 403},
	} {
		code, body, h := getSite(t, port, "site.test", tc.uri)
		if code != tc.status || tc.body != "" && body != tc.body || tc.mime != "" && !strings.HasPrefix(h.Get("Content-Type"), tc.mime) {
			t.Errorf("%s -> %d %q %s", tc.uri, code, body, h.Get("Content-Type"))
		}
	}
	if runtime.GOOS == "linux" {
		_, body, _ := getSite(t, port, "site.test", "/assets/linked.txt")
		if body == "private" {
			t.Fatal("static symlink exposed")
		}
	}
	for _, bad := range []string{filepath.Join(assets, "missing"), filepath.Join(assets, "site.css"), dir, filepath.Join(dir, "nginx", "logs"), filepath.Dir(dir)} {
		s.Revision++
		s.Sites[0].Routes[1].StaticPath = bad
		if err := r.Apply(s); err == nil {
			t.Fatalf("accepted invalid static directory %s", bad)
		}
		if n, ok := r.actual(); !ok || n != 1 {
			t.Fatal("previous revision was lost")
		}
	}
	if code, body, _ := getSite(t, port, "site.test", "/assets/site.css"); code != 200 || body != "body {}" {
		t.Fatal("old files unavailable after failure")
	}
	if e := os.Remove(filepath.Join(assets, "entry.html")); e != nil {
		t.Fatal(e)
	}
	restored, e := openRuntime(dir, r.Binary)
	if e != nil {
		t.Fatal(e)
	}
	if e = restored.recover(); e == nil || !strings.Contains(e.Error(), "SPA index") {
		t.Fatal("cold recovery did not verify committed asset paths", e)
	}
	if code, _, _ := getSite(t, port, "site.test", "/assets/dashboard/42"); code != 404 {
		t.Fatalf("SPA index disappeared: HTTP %d", code)
	}
}

func TestRealHTTP2StreamsSSEBeforeUpstreamCompletes(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "::1"} {
		t.Run(addr, func(t *testing.T) { testHTTP2Stream(t, addr) })
	}
}

func testHTTP2Stream(t *testing.T, addr string) {
	r, _ := testRuntime(t)
	r.state.BindIP = "127.0.0.1"
	ipv6 := addr == "::1"
	if ipv6 {
		if err := r.local().checkIPv6(); err != nil {
			t.Skip(err)
		}
	}
	if !r.http2 {
		t.Skip("test Nginx needs ngx_http_v2_module and 1.25.1 or newer")
	}
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.ProtoMajor != 1 || req.ProtoMinor != 1 || req.Header.Get("Accept-Encoding") != "" {
			http.Error(w, "upstream protocol/encoding", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "yes")
		w.Header().Set("Cache-Control", "public")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
			fmt.Fprint(w, "data: second\n\n")
		case <-req.Context().Done():
		}
	}))
	defer upstream.Close()
	port := testPort(t)
	cert := testCert(t, "sse.test")
	s := protocol.Snapshot{Revision: 1, Certificates: []protocol.Certificate{cert}, Sites: []protocol.Site{{ID: "stream", Domains: []string{"sse.test"}, Enabled: true, HTTPSPort: port, CertificateID: cert.ID, HTTP2: true, IPv6: ipv6, Routes: []protocol.Route{{Path: "/events", Target: upstream.URL, SSE: true}}}}}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cert.ChainPEM))
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(addr, fmt.Sprint(port)))
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	req, _ := http.NewRequest("GET", "https://sse.test/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 || resp.StatusCode != 200 || resp.TLS.NegotiatedProtocol != "h2" || resp.Header.Get("Content-Encoding") != "" || resp.Header.Get("Cache-Control") != "no-store, no-transform" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("stream response: %s %d %v", resp.Proto, resp.StatusCode, resp.Header)
	}
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first event %q: %v", line, err)
	}
	close(release)
	tail, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(tail), "data: second") {
		t.Fatalf("second event %q: %v", tail, err)
	}
}
