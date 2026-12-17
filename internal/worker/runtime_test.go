package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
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

func testPort(t *testing.T) int {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func getSite(t *testing.T, port int, host, path string) (int, string, http.Header) {
	t.Helper()
	cli := &http.Client{Timeout: 3 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{DisableKeepAlives: true}}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	req.Host = host
	resp, e := cli.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		t.Fatal(e)
	}
	return resp.StatusCode, string(b), resp.Header
}
func testCert(t *testing.T, name string) protocol.Certificate {
	t.Helper()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := x509.Certificate{SerialNumber: big.NewInt(123), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{name}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, e := x509.CreateCertificate(rand.Reader, &cert, &cert, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	return protocol.Certificate{ID: "cert", ChainPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), KeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))}
}
func testRuntime(t *testing.T) (*Runtime, string) {
	t.Helper()
	bin := os.Getenv("NGP_TEST_NGINX")
	if bin == "" {
		t.Skip("set NGP_TEST_NGINX to run real Nginx tests")
	}
	dir := t.TempDir()
	r, e := openRuntime(dir, bin)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, ok := r.actual(); ok {
			_ = r.invoke("entry.conf", "-s", "quit")
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if _, ok := r.actual(); !ok {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	})
	return r, dir
}

func TestRealRuntimePublishRollbackAndColdRecovery(t *testing.T) {
	r, dir := testRuntime(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { fmt.Fprintf(w, "%s %s", req.URL.Path, req.Host) }))
	defer backend.Close()
	port := testPort(t)
	s := protocol.Snapshot{Revision: 1, LogPolicy: protocol.LogPolicy{Enabled: true}, Upstreams: []protocol.Upstream{{ID: "backend", Algorithm: "least_conn", Servers: []protocol.UpstreamServer{{Address: strings.TrimPrefix(backend.URL, "http://"), Weight: 3}}}}, Sites: []protocol.Site{{ID: "one", Enabled: true, HTTPPort: port, Domains: []string{"site.test"}, Routes: []protocol.Route{{Path: "/app/", UpstreamID: "backend", StripPrefix: true, WebSocket: true}}}}}
	if e := r.Apply(s); e != nil {
		t.Fatal(e)
	}
	if code, body, _ := getSite(t, port, "site.test", "/app/hello"); code != 200 || body != "/hello site.test" {
		t.Fatalf("proxy result %d %s", code, body)
	}
	if code, _, _ := getSite(t, port, "other.test", "/app/hello"); code != 404 {
		t.Fatal("unknown virtual host served")
	}
	logs := r.query(protocol.LogQuery{ID: "q", SiteID: "one", Kind: "access", Status: 200})
	if len(logs.Entries) != 1 || logs.Entries[0].Revision != 1 {
		t.Fatalf("access log: %+v", logs)
	}
	s.Revision = 2
	s.Sites[0].HTTPSPort = testPort(t)
	s.Sites[0].RedirectHTTPS = true
	s.Sites[0].CertificateID = "cert"
	s.Certificates = []protocol.Certificate{testCert(t, "site.test")}
	if e := r.Apply(s); e != nil {
		t.Fatal(e)
	}
	redirect := fmt.Sprintf("https://site.test:%d", s.Sites[0].HTTPSPort)
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		code, _, h := getSite(t, port, "site.test", "/app/hello")
		if code == 308 && strings.HasPrefix(h.Get("Location"), redirect) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("redirect %d %v", code, h)
		}
	}
	certificate := s.Certificates[0]
	s.Revision = 3
	s.Certificates[0].KeyPEM = testCert(t, "site.test").KeyPEM
	if e := r.Apply(s); e == nil || !strings.Contains(e.Error(), "private key does not match") {
		t.Fatalf("a mismatched private key should be rejected before reload: %v", e)
	}
	s.Certificates[0] = certificate
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		n, ok := r.actual()
		if ok && n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rolled back to %d", n)
		}
	}
	if e := r.invoke("entry.conf", "-s", "quit"); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 100; i++ {
		if _, ok := r.actual(); !ok {
			if _, err := os.Stat(filepath.Join(r.Dir, "nginx.pid")); os.IsNotExist(err) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	restored, e := openRuntime(dir, r.Binary)
	if e != nil {
		t.Fatal(e)
	}
	if e = restored.recover(); e != nil {
		t.Fatal(e)
	}
	if n, ok := restored.actual(); !ok || n != 2 {
		t.Fatal("cold recovery failed")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(certificate.ChainPEM)) {
		t.Fatal("could not load the installed site certificate")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp4", fmt.Sprintf("127.0.0.1:%d", s.Sites[0].HTTPSPort), &tls.Config{
		ServerName: "site.test", RootCAs: pool, MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("last confirmed certificate was not restored: %v", err)
	}
	conn.Close()
	blocker, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer blocker.Close()
	s.Sites[0].HTTPPort = blocker.Addr().(*net.TCPAddr).Port
	if e := restored.Apply(s); e == nil {
		t.Fatal("occupied port reported success")
	}
	if n, ok := restored.actual(); !ok || n != 2 {
		t.Fatal("old runtime lost after occupied port")
	}
	if code, _, _ := getSite(t, port, "site.test", "/app/hello"); code != 308 {
		t.Fatal("previous listener not restored")
	}
}
func TestStructuredConfigRejectsInjection(t *testing.T) {
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "site", Enabled: true, HTTPPort: 8080, Domains: []string{"ok.test"}, Routes: []protocol.Route{{Path: "/", Target: "http://localhost:9011"}}}}}
	if _, e := Render(s, "test", 8900, "instance", true); e != nil {
		t.Fatal(e)
	}
	for _, target := range []string{"http://host/;include", "http://host:15foo", "http://user:pass@host", "http://host/#frag", "http://ho$st:80", "http://host/$inject"} {
		s.Sites[0].Routes[0].Target = target
		if _, e := Render(s, "test", 8900, "instance", true); e == nil {
			t.Errorf("accepted %q", target)
		}
	}
}
func TestSignedUpgradeRefusesBadKeyOrAlteredPayload(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	api := newAPI(identity{ReleasePublicKey: base64.StdEncoding.EncodeToString(pub)})
	payload := []byte("some test bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer server.Close()
	api.id.Master = server.URL
	rel := protocol.Release{ID: "id", Version: "v3", OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: strings.Repeat("0", 64), Size: int64(len(payload))}
	dir := t.TempDir()
	if _, e := downloadUpgrade(context.Background(), dir, api, rel); e == nil || !strings.Contains(e.Error(), "signature") {
		t.Fatal(e)
	}
	rel.Sign(key)
	if _, e := downloadUpgrade(context.Background(), dir, api, rel); e == nil || !strings.Contains(e.Error(), "SHA256") {
		t.Fatal(e)
	}
	var st upgradeState
	if e := loadUpgrade(dir, &st); e != nil || st.Pending != "" || st.Active != "" {
		t.Fatal("invalid release was staged")
	}
}

func TestBindIPAppliesToHTTPHTTPSAndChallenges(t *testing.T) {
	s := protocol.Snapshot{Revision: 8, Certificates: []protocol.Certificate{{ID: "cert"}}, Sites: []protocol.Site{{ID: "s", Enabled: true, Domains: []string{"site.test"}, HTTPPort: 8080, HTTPSPort: 8443, CertificateID: "cert"}}, Challenges: []protocol.Challenge{{Domain: "pending.test", Token: "token", KeyAuthorization: "token.key"}}}
	conf, err := render(s, t.TempDir(), 48888, "instance", true, localConfig{IPv4: "127.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"listen 127.0.0.2:8080;", "listen 127.0.0.2:8443 ssl;", "listen 127.0.0.2:80;", "listen 127.0.0.2:8443 ssl default_server;", "listen 127.0.0.1:48888;"} {
		if !strings.Contains(conf, fragment) {
			t.Error("missing " + fragment)
		}
	}
	if _, e := render(s, t.TempDir(), 48888, "instance", true, localConfig{IPv4: "127.0.0.2;"}); e == nil {
		t.Fatal("invalid bind address was accepted")
	}
}

// During a graceful reload an old worker can still accept connections after
// the first new worker answers /revision. Only retry the previous response.
func checkAfterReload(t *testing.T, port int, host string, previous, want int) string {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		got, body, _ := getSite(t, port, host, "/")
		if got == want {
			return body
		}
		if got != previous || time.Now().After(deadline) {
			t.Fatalf("%s returned %d after reload, want %d", host, got, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
