package worker

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRuntimeLimitsAndLocalBindings(t *testing.T) {
	for _, p := range []protocol.LogPolicy{{WorkerProcesses: "257"}, {WorkerProcesses: "01"}, {WorkerProcesses: "1;"}, {WorkerConnections: 63}, {WorkerConnections: 65536}} {
		if _, _, err := RuntimeLimits(p, "linux"); err == nil {
			t.Fatalf("accepted invalid policy %+v", p)
		}
	}
	for _, osName := range []string{"linux", "windows"} {
		p := protocol.LogPolicy{WorkerProcesses: "auto", WorkerConnections: 4096}
		procs, conns, err := RuntimeLimits(p, osName)
		want := "auto"
		if osName == "windows" {
			want = "1"
		}
		if err != nil || procs != want || conns != 4096 {
			t.Fatalf("limits %s: %s %d %v", osName, procs, conns, err)
		}
	}
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "app", Enabled: true, Domains: []string{"test.local"}, HTTPPort: 8080, IPv6: true}}}
	if _, err := render(s, t.TempDir(), 8888, "test", false, localConfig{IPv4: "192.0.2.1"}); err == nil {
		t.Fatal("implicitly widened interface-specific bind")
	}
	for _, ip := range []string{"127.0.0.1", "::ffff:127.0.0.1", "[::1]", "::;"} {
		if err := (localConfig{IPv6: ip}).validate(); err == nil {
			t.Fatalf("invalid bind accepted %q", ip)
		}
	}
	for _, n := range []int{-2, 1025} {
		s.Sites[0].MaxBodyMiB = n
		if _, err := Render(s, t.TempDir(), 8888, "test", false); err == nil {
			t.Fatalf("invalid upload limit %d", n)
		}
	}
}

func TestIndependentHTTPAddressFamily(t *testing.T) {
	enable := true
	site := protocol.Site{
		ID: "app", Enabled: true, Domains: []string{"test.local"}, HTTPPort: 80, HTTPSPort: 443,
		CertificateID: "cert", HTTPIPv6: &enable,
		ManagedIngress: &protocol.ManagedIngress{HTTP: "return 301 https://$host$request_uri;", HTTPS: "return 200;"},
	}
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}, Certificates: []protocol.Certificate{{ID: "cert"}}}
	config, err := Render(snap, t.TempDir(), 8888, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config, "listen 80; listen [::]:80;") || strings.Contains(config, "listen [::]:443") {
		t.Fatal("only the HTTP listener should bind IPv6")
	}
	enable = false
	snap.Sites[0].IPv6 = true
	config, err = Render(snap, t.TempDir(), 8888, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config, "listen 443 ssl; listen [::]:443 ssl;") || strings.Contains(config, "listen [::]:80") {
		t.Fatal("only the HTTPS listener should bind IPv6")
	}
}

func TestNginxUserIsExplicitAndLocal(t *testing.T) {
	snapshot := protocol.Snapshot{Revision: 1}
	dir := t.TempDir()
	config, err := Render(snapshot, dir, 8888, "test", false)
	if err != nil || strings.Contains(config, "user ") {
		t.Fatalf("default render must leave the Nginx user unset: %v\n%s", err, config)
	}
	for _, local := range []localConfig{
		{OS: "windows", NginxUser: "root"},
		{OS: "linux", NginxUser: "root; include /tmp/unsafe;"},
		{OS: "linux", NginxUser: "root root"},
		{OS: "linux", NginxUser: "root\n"},
	} {
		if _, err := render(snapshot, dir, 8888, "test", false, local); err == nil {
			t.Fatalf("accepted invalid worker account %+v", local)
		}
	}
	config, err = render(snapshot, dir, 8888, "test", false, localConfig{OS: "linux", NginxUser: "root"})
	if os.Geteuid() != 0 {
		if err == nil || !strings.Contains(err.Error(), "running the Worker as root") {
			t.Fatalf("non-root Nginx should reject an explicit worker account: %v", err)
		}
		return
	}
	if err != nil || !strings.HasPrefix(config, "user root;\n") {
		t.Fatalf("explicit worker account must precede the Nginx blocks: %v\n%s", err, config)
	}
}

func localRequest(t *testing.T, method, scheme, addr, host, path string, body []byte) (int, string) {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{ServerName: host, InsecureSkipVerify: true}}
	cli := http.Client{Transport: tr, Timeout: 4 * time.Second}
	req, err := http.NewRequest(method, scheme+"://"+addr+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	res, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func TestRealDualStackBodyLimitAndCustomLogs(t *testing.T) {
	r, data := testRuntime(t)
	r.state.BindIP, r.state.BindIPv6 = "127.0.0.1", "::1"
	if err := r.local().checkIPv6(); err != nil {
		t.Skip(err)
	}
	r.state.LogsDir = t.TempDir()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n, err := io.Copy(io.Discard, req.Body)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		fmt.Fprint(w, n)
	}))
	defer backend.Close()
	cert := testCert(t, "dual.test")
	port, tlsPort := testPort(t), testPort(t)
	site := protocol.Site{ID: "dual", Domains: []string{"dual.test"}, Enabled: true, HTTPPort: port, HTTPSPort: tlsPort, CertificateID: cert.ID, IPv6: true, MaxBodyMiB: 2, Routes: []protocol.Route{{Path: "/", Target: backend.URL}}}
	v4only := protocol.Site{ID: "legacy", Domains: []string{"v4.test"}, Enabled: true, HTTPPort: port, Routes: site.Routes}
	s := protocol.Snapshot{Revision: 1, Certificates: []protocol.Certificate{cert}, Sites: []protocol.Site{site, v4only}, LogPolicy: protocol.LogPolicy{Enabled: true, WorkerProcesses: "2", WorkerConnections: 2048}}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"127.0.0.1", "::1"} {
		addr := net.JoinHostPort(ip, strconv.Itoa(port))
		for _, size := range []int{(1 << 20) + 1, 2 << 20, (2 << 20) + 1} {
			want := 200
			if size > 2<<20 {
				want = 413
			}
			code, msg := localRequest(t, "POST", "http", addr, "dual.test", "/", make([]byte, size))
			if code != want || want == 200 && msg != strconv.Itoa(size) {
				t.Fatalf("upload via %s (%d bytes): %d, %s", ip, size, code, msg)
			}
		}
		if code, _ := localRequest(t, "GET", "https", net.JoinHostPort(ip, strconv.Itoa(tlsPort)), "dual.test", "/", nil); code != 200 {
			t.Fatalf("HTTPS %s: %d", ip, code)
		}
	}
	if code, _ := localRequest(t, "POST", "http", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "v4.test", "/", make([]byte, (1<<20)+1)); code != 413 {
		t.Fatalf("legacy upload limit %d", code)
	}
	if code, _ := localRequest(t, "GET", "http", net.JoinHostPort("::1", strconv.Itoa(port)), "v4.test", "/", nil); code != 404 {
		t.Fatalf("IPv4-only vhost leaked on IPv6: %d", code)
	}
	r.note("info", "custom logs")
	for _, k := range []string{"access", "error", "worker", "startup"} {
		if _, e := os.Stat(filepath.Join(r.state.LogsDir, k+".log")); e != nil {
			t.Fatal(e)
		}
		if _, e := os.Stat(filepath.Join(r.Dir, "logs", k+".log")); !errors.Is(e, os.ErrNotExist) {
			t.Fatalf("duplicate log %s: %v", k, e)
		}
	}
	if got := r.query(protocol.LogQuery{Kind: "access", SiteID: "dual", Status: 413}); len(got.Entries) != 2 {
		t.Fatalf("custom-path query: %+v", got)
	}
	if err := r.checkMounts([]staticMount{{Directory: r.state.LogsDir}}); err == nil {
		t.Fatal("private log directory exposed as a static site")
	}
	if runtime.GOOS == "linux" {
		pid, err := os.ReadFile(filepath.Join(r.Dir, "nginx.pid"))
		if err != nil {
			t.Fatal(err)
		}
		parent := strings.TrimSpace(string(pid))
		children, err := os.ReadFile(filepath.Join("/proc", parent, "task", parent, "children"))
		if err != nil {
			t.Fatal(err)
		}
		if len(strings.Fields(string(children))) != 2 {
			t.Fatalf("expected two nginx workers: %s", children)
		}
	}
	s.Revision = 7
	s.Sites[0].MaxBodyMiB = 2048
	if e := r.Apply(s); e == nil {
		t.Fatal("invalid body limit accepted")
	}
	if err := r.invoke("entry.conf", "-s", "quit"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, err := os.Stat(filepath.Join(r.Dir, "nginx.pid"))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("cold restart: managed process did not exit: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	restored, err := openRuntime(data, r.Binary)
	if err != nil {
		t.Fatal(err)
	}
	if restored.state.Revision != 1 || restored.state.RevisionHighWater != 7 || restored.state.BindIPv6 != "::1" || restored.state.LogsDir != r.state.LogsDir {
		t.Fatalf("durable runtime state %+v", restored.state)
	}
	if err := restored.recover(); err != nil {
		t.Fatal(err)
	}
}

func TestRealHTTP01DualStackPort80(t *testing.T) {
	if os.Getenv("NGP_TEST_ISOLATED_PORT80") != "1" {
		t.Skip("requires private network namespace with loopback port 80")
	}
	r, _ := testRuntime(t)
	r.state.BindIP, r.state.BindIPv6 = "127.0.0.1", "::1"
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "v4", Domains: []string{"v4.test"}, Enabled: true, HTTPPort: 80}, {ID: "dual", Domains: []string{"dual.test"}, Enabled: true, HTTPPort: 80, IPv6: true}, {ID: "other", Domains: []string{"other.test"}, Enabled: true, HTTPPort: 9880, IPv6: true}}}
	for _, d := range []string{"v4.test", "dual.test", "only-acme.test", "other.test"} {
		s.Challenges = append(s.Challenges, protocol.Challenge{Domain: d, Token: "t", KeyAuthorization: "t." + d})
	}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"127.0.0.1", "::1"} {
		for _, c := range s.Challenges {
			code, body := localRequest(t, "GET", "http", net.JoinHostPort(ip, "80"), c.Domain, "/.well-known/acme-challenge/t", nil)
			if code != 200 || body != c.KeyAuthorization {
				t.Fatalf("challenge %s via %s: %d %s", c.Domain, ip, code, body)
			}
		}
	}
}
