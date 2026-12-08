package worker

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRealSiteHTTPPolicy(t *testing.T) {
	r, _ := testRuntime(t)
	r.state.BindIP = "127.0.0.1"
	var hits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Origin-Hit", fmt.Sprint(hits.Add(1)))
		w.Header().Set("X-Origin-Method", req.Method)
		w.Header().Set("X-Origin-Range", req.Header.Get("Range"))
		w.Header().Set("X-Origin-If-None-Match", req.Header.Get("If-None-Match"))
		w.Header().Set("Strict-Transport-Security", "max-age=1")
		switch req.URL.Path {
		case "/set-cookie.js":
			w.Header().Set("Set-Cookie", "user=secret")
		case "/private.png":
			w.Header().Set("Cache-Control", "private, max-age=600")
		case "/no-store.css":
			w.Header().Set("Cache-Control", "no-store")
		case "/error.js":
			w.Header().Set("Cache-Control", "max-age=600")
			w.WriteHeader(404)
		case "/moved.js":
			w.Header().Set("Location", "/asset.js")
			w.WriteHeader(301)
		case "/redirect.js":
			w.Header().Set("Location", "/asset.js")
			w.WriteHeader(302)
		case "/partial.js":
			w.Header().Set("Cache-Control", "max-age=600")
			w.WriteHeader(206)
		case "/upload":
			n, err := io.Copy(io.Discard, req.Body)
			if err != nil {
				http.Error(w, "incomplete body", 500)
				return
			}
			fmt.Fprint(w, n)
			return
		}
		fmt.Fprint(w, "origin")
	}))
	defer origin.Close()
	plain, secure := testPort(t), testPort(t)
	cert := testCert(t, "*.policy.test")
	site := protocol.Site{ID: "policy", Enabled: true, Domains: []string{"a.policy.test", "b.policy.test"}, HTTPPort: plain, HTTPSPort: secure, CertificateID: cert.ID, HSTS: true, MaxBodyMiB: -1,
		Routes: []protocol.Route{{Path: "/", Target: origin.URL, CacheStatic: true, WebSocket: true}, {Path: "/f/", Target: origin.URL}, {Path: "/sse/", Target: origin.URL, SSE: true}}}
	snap := protocol.Snapshot{Revision: 1, Certificates: []protocol.Certificate{cert}, Sites: []protocol.Site{site}}
	if err := r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cert.ChainPEM))
	cli := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "a.policy.test"}}, CheckRedirect: noRedirect, Timeout: 4 * time.Second}
	type result struct {
		code    int
		headers http.Header
		body    string
	}
	fetch := func(method, host, path string, headers map[string]string, body []byte) result {
		t.Helper()
		req, err := http.NewRequest(method, fmt.Sprintf("https://127.0.0.1:%d%s", secure, path), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Header.Values("Strict-Transport-Security"); len(got) != 1 || got[0] != "max-age=31536000; includeSubDomains; preload" {
			t.Fatalf("%s TLS HSTS %v", path, got)
		}
		return result{resp.StatusCode, resp.Header, string(raw)}
	}
	host := "a.policy.test"
	hit := func(method, host, path string, headers map[string]string) string {
		t.Helper()
		v := fetch(method, host, path, headers, nil).headers.Get("X-Origin-Hit")
		if v == "" {
			t.Fatalf("%s: missing upstream hit", path)
		}
		return v
	}
	for _, path := range []string{"/file.JS?q=one", "/file.css.map", "/moved.js", "/redirect.js"} {
		first := hit("GET", host, path, nil)
		if hit("GET", host, path, nil) != first {
			t.Errorf("%s was never cached", path)
		}
	}
	warm := hit("GET", host, "/file.JS?q=one", nil)
	if warm == hit("GET", "b.policy.test", "/file.JS?q=one", nil) || warm == hit("GET", host, "/file.JS?q=two", nil) {
		t.Fatal("cached response leaked across host or query")
	}
	for i, header := range []map[string]string{{"Cookie": "id=one"}, {"Authorization": "0"}, {"Upgrade": "websocket", "Connection": "Upgrade"}, {"Pragma": "no-cache"}, {"Cache-Control": "no-cache"}} {
		path := fmt.Sprintf("/private-%d.png", i)
		private := hit("GET", host, path, header)
		public := hit("GET", host, path, nil)
		if private == public || public == hit("GET", host, path, header) || public != hit("GET", host, path, nil) {
			t.Fatalf("bad request cache bypass for case %d", i)
		}
	}
	for _, path := range []string{"/no-extension", "/set-cookie.js", "/private.png", "/no-store.css", "/error.js", "/partial.js", "/sse/stream.js", "/f/file.jpg"} {
		first := hit("GET", host, path, nil)
		if hit("GET", host, path, nil) == first {
			t.Errorf("%s unexpectedly cached", path)
		}
	}
	if v := fetch("HEAD", host, "/f/file.jpg", nil, nil); v.headers.Get("X-Origin-Method") != "HEAD" || v.body != "" {
		t.Fatal("download HEAD converted to GET")
	}
	if res := fetch("GET", host, "/file.JS?q=one", map[string]string{"If-None-Match": `"etag"`}, nil); res.headers.Get("X-Origin-If-None-Match") != `"etag"` || res.headers.Get("X-Origin-Hit") == warm {
		t.Fatal("conditional GET failed to reach upstream")
	}
	firstWrite := hit("POST", host, "/write.js", nil)
	if hit("POST", host, "/write.js", nil) == firstWrite {
		t.Fatal("POST was cached")
	}
	first := fetch("GET", host, "/range.png", map[string]string{"Range": "bytes=0-10"}, nil)
	second := fetch("GET", host, "/range.png", map[string]string{"Range": "bytes=11-20"}, nil)
	if first.headers.Get("X-Origin-Range") != "bytes=0-10" || second.headers.Get("X-Origin-Range") != "bytes=11-20" || first.headers.Get("X-Origin-Hit") == second.headers.Get("X-Origin-Hit") || hit("GET", host, "/range.png", nil) == first.headers.Get("X-Origin-Hit") {
		t.Fatal("range identity was lost")
	}
	body := bytes.Repeat([]byte{'x'}, (2<<20)+37)
	if out := fetch("POST", host, "/upload", nil, body); out.code != 200 || out.body != fmt.Sprint(len(body)) {
		t.Fatalf("large request: %d %q", out.code, out.body)
	}
	if code, _, head := getSite(t, plain, host, "/plain"); code != 200 || head.Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS present on plain HTTP")
	}
	snap.Revision++
	snap.Sites[0].RedirectHTTPS = true
	snap.Sites[0].RedirectHTTPSStatus = 301
	if err := r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	// During graceful reload an old worker can still accept briefly after the
	// new worker answers the revision probe. Check the settled public listeners.
	until := time.Now().Add(3 * time.Second)
	for {
		code, _, head := getSite(t, plain, host, "/path?key=value")
		if code == 301 &&
			head.Get("Location") == fmt.Sprintf("https://%s:%d/path?key=value", host, secure) &&
			head.Get("Strict-Transport-Security") == "" &&
			warm != hit("GET", host, "/file.JS?q=one", nil) {
			break
		}
		if time.Now().After(until) {
			t.Fatal("old cache namespace or redirect remained active after reload")
		}
		time.Sleep(30 * time.Millisecond)
	}
}
func TestHTTPPolicyValidation(t *testing.T) {
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "test", Enabled: true, Domains: []string{"host.test"}, HTTPPort: 8080, Routes: []protocol.Route{{Path: "/", Target: "http://host.test"}}}}}
	rendered := func(want bool) string {
		t.Helper()
		v, err := Render(s, "/tmp/ngp", 18080, "preview", true)
		if (err == nil) != want {
			t.Fatalf("validation: %v", err)
		}
		return v
	}
	if strings.Contains(rendered(true), "proxy_cache_path") {
		t.Fatal("cache allocated for legacy configuration")
	}
	site := &s.Sites[0]
	site.RedirectHTTPSStatus = 307
	rendered(false)
	site.RedirectHTTPSStatus = 0
	site.HSTS = true
	rendered(false)
	site.HSTS = false
	site.MaxBodyMiB = -2
	rendered(false)
	site.MaxBodyMiB = -1
	if !strings.Contains(rendered(true), "client_max_body_size 0;") {
		t.Fatal("unlimited body missing")
	}
	route := &site.Routes[0]
	route.CacheStatic = true
	route.SSE = true
	rendered(false)
	route.SSE = false
	route.Type = "static"
	rendered(false)
}
