package master

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

type fixture struct {
	t      *testing.T
	core   *Server
	server *httptest.Server
	client *http.Client
}

func fixtureAt(t *testing.T, dir string) *fixture {
	t.Helper()
	s, err := New(Options{DataDir: dir, ArtifactsDir: filepath.Join(dir, "bin"), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(s)
	jar, _ := cookiejar.New(nil)
	f := &fixture{t, s, h, &http.Client{Jar: jar}}
	t.Cleanup(func() { h.Close(); s.Close() })
	f.authenticate(legacyConsoleUser)
	return f
}
func (f *fixture) authenticate(userID string) {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodPost, f.server.URL, nil)
	out := httptest.NewRecorder()
	if _, err := f.core.startSession(out, req, userID, time.Now(), nil); err != nil {
		f.t.Fatal(err)
	}
	f.client.Jar.SetCookies(req.URL, out.Result().Cookies())
}
func newFixture(t *testing.T) *fixture { return fixtureAt(t, t.TempDir()) }
func (f *fixture) call(method, path string, in any, code int, token string, out any) []byte {
	f.t.Helper()
	var body io.Reader
	if in != nil {
		b, e := json.Marshal(in)
		if e != nil {
			f.t.Fatal(e)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.server.URL+path, body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := f.client.Do(req)
	if e != nil {
		f.t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		f.t.Fatal(e)
	}
	if resp.StatusCode != code {
		f.t.Fatalf("%s %s expected %d, got %d: %s", method, path, code, resp.StatusCode, b)
	}
	if out != nil {
		if e = json.Unmarshal(b, out); e != nil {
			f.t.Fatal(e)
		}
	}
	return b
}
func (f *fixture) node(name string) (string, string) {
	f.t.Helper()
	var node struct{ ID, Token string }
	f.call("POST", "/api/nodes", map[string]string{"name": name, "address": "127.0.0.1"}, 200, "", &node)
	return node.ID, node.Token
}
func joinInput(token string) protocol.JoinRequest {
	return protocol.JoinRequest{Token: token, Hostname: "test-host", OS: "linux", Arch: "amd64", Version: "v1"}
}
func (f *fixture) joined(name string) protocol.JoinResponse {
	f.t.Helper()
	_, token := f.node(name)
	var n protocol.JoinResponse
	f.call("POST", protocol.JoinPath, joinInput(token), 200, "", &n)
	return n
}
func (f *fixture) site(node, name string, port int) protocol.Site {
	f.t.Helper()
	v := protocol.Site{Name: name, Enabled: true, Domains: []string{name + ".test"}, HTTPPort: port, NodeIDs: []string{node}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:9000"}}}
	var out protocol.Site
	f.call("POST", "/api/services", v, 200, "", &out)
	return out
}
func (f *fixture) publish(node string) int64 {
	f.t.Helper()
	var result struct{ Revisions map[string]int64 }
	f.call("POST", "/api/nodes/"+node+"/publish", nil, 200, "", &result)
	return result.Revisions[node]
}
func TestEnrollmentScopeAndPersistence(t *testing.T) {
	dir := t.TempDir()
	f := fixtureAt(t, dir)
	node, token := f.node("first")
	path := filepath.Join(dir, "bin")
	if e := os.Mkdir(path, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(path, "worker-linux-amd64"), []byte("bootstrap fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if string(f.call("GET", "/api/bootstrap/linux/amd64", nil, 200, token, nil)) != "bootstrap fixture" {
		t.Fatal("wrong artifact")
	}
	// Use independent HTTP clients. Exactly one concurrent enrollment consumes the token.
	type outcome struct {
		code int
		n    protocol.JoinResponse
		err  error
	}
	outcomes := make(chan outcome, 2)
	for range 2 {
		go func() {
			b, _ := json.Marshal(joinInput(token))
			resp, e := http.Post(f.server.URL+protocol.JoinPath, "application/json", bytes.NewReader(b))
			if e != nil {
				outcomes <- outcome{err: e}
				return
			}
			defer resp.Body.Close()
			var n protocol.JoinResponse
			_ = json.NewDecoder(resp.Body).Decode(&n)
			outcomes <- outcome{resp.StatusCode, n, nil}
		}()
	}
	success, refused := 0, 0
	var enrolled protocol.JoinResponse
	for range 2 {
		v := <-outcomes
		if v.err != nil {
			t.Fatal(v.err)
		}
		switch v.code {
		case 200:
			success++
			enrolled = v.n
		case 401:
			refused++
		}
	}
	if success != 1 || refused != 1 || enrolled.NodeID != node || enrolled.ReleasePublicKey == "" {
		t.Fatal("non-atomic enrollment")
	}
	f.call("GET", "/api/bootstrap/linux/amd64", nil, 401, token, nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: "other"}, 403, enrolled.Token, nil)
	req, _ := http.NewRequest("GET", f.server.URL+"/api/nodes", nil)
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("unprotected admin route")
	}
	f.server.Close()
	f.core.Close()
	s, e := New(Options{DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r := httptest.NewRequest("POST", protocol.SyncPath, nil)
	r.Header.Set("Authorization", "Bearer "+enrolled.Token)
	if result, e := workerIdentity(s.db, r); e != nil || result != node {
		t.Fatal("identity did not survive restart")
	}
	var key signingKey
	if err := transaction(s.db, func(tx *sql.Tx) error { var e error; key, e = releaseKey(tx); return e }); err != nil || key.public() != enrolled.ReleasePublicKey {
		t.Fatal("release verification key changed")
	}
}
func TestFrozenReleaseRollbackAndMigration(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("source"), f.joined("destination")
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Host == "" {
			t.Error("missing host-aware probe")
		}
		w.WriteHeader(204)
	}))
	defer entry.Close()
	_, p, _ := net.SplitHostPort(entry.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	v := f.site(a.NodeID, "alpha", port)
	original := f.publish(a.NodeID)
	f.call("POST", "/api/publish", map[string]any{"nodeIds": []string{a.NodeID, "missing"}}, 404, "", nil)
	n, _ := load[Node](f.core.db, "node", a.NodeID)
	if n.DesiredRevision != original {
		t.Fatal("partial batch publish committed")
	}
	v.Name = "draft"
	f.call("PUT", "/api/services/"+v.ID, v, 200, "", &v)
	revision1, e := revision(f.core.db, a.NodeID, original)
	if e != nil || revision1.Sites[0].Name != "alpha" {
		t.Fatal("draft altered old snapshot")
	}
	f.call("POST", "/api/nodes/"+a.NodeID+"/rollback", map[string]int64{"revision": original}, 200, "", nil)
	n, _ = load[Node](f.core.db, "node", a.NodeID)
	if n.DesiredRevision <= original {
		t.Fatal("rollback did not create a new version")
	}
	var snap protocol.SyncResponse
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, Version: "v1"}, 200, a.Token, &snap)
	if snap.Snapshot == nil || snap.Snapshot.Sites[0].Name != "alpha" {
		t.Fatal("worker received the wrong snapshot")
	}
	input := map[string]any{"sourceId": a.NodeID, "targetId": b.NodeID, "allowLocalUpstreams": true}
	// A display-only rename is safe, while a real route draft must still block migration.
	v.Routes[0].Target = "http://127.0.0.1:9010"
	f.call("PUT", "/api/services/"+v.ID, v, 200, "", &v)
	f.call("POST", "/api/migrations", input, 409, "", nil)
	v.Routes[0].Target = "http://127.0.0.1:9000"
	f.call("PUT", "/api/services/"+v.ID, v, 200, "", &v)
	input["allowLocalUpstreams"] = false
	f.call("POST", "/api/migrations", input, 409, "", nil)
	input["allowLocalUpstreams"] = true
	var m migration
	f.call("POST", "/api/migrations", input, 200, "", &m)
	path := "/api/migrations/" + m.ID
	f.call("POST", path+"/commit", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 409, "", nil)
	// Simulate the Worker receipt. Real nginx transaction behavior is exercised by Worker tests.
	dst, _ := load[Node](f.core.db, "node", b.NodeID)
	dst.AppliedRevision = m.TargetRevision
	dst.LastSeen = time.Now()
	if err := put(f.core.db, "node", dst.ID, dst); err != nil {
		t.Fatal(err)
	}
	f.call("POST", path+"/verify", nil, 200, "", &m)
	if m.Status != "verified" || len(m.Probes) == 0 {
		t.Fatal("missing external probe")
	}
	f.call("POST", path+"/commit", nil, 200, "", nil)
	site, _ := load[protocol.Site](f.core.db, "site", v.ID)
	if len(site.NodeIDs) != 1 || site.NodeIDs[0] != b.NodeID {
		t.Fatal("assignment did not move")
	}
	source, _ := load[Node](f.core.db, "node", a.NodeID)
	if source.DesiredRevision != m.SourceRevision {
		t.Fatal("old config removed before drain")
	}
	f.call("POST", "/api/nodes/"+a.NodeID+"/publish", nil, 409, "", nil)
	f.call("POST", path+"/retire", nil, 200, "", nil)
	source, _ = load[Node](f.core.db, "node", a.NodeID)
	old, e := revision(f.core.db, a.NodeID, source.DesiredRevision)
	if e != nil || len(old.Sites) != 0 {
		t.Fatal("retirement did not remove old service")
	}
}
func TestTelemetryLogsAndRetention(t *testing.T) {
	f := newFixture(t)
	n := f.joined("metrics")
	v := f.site(n.NodeID, "site", 8123)
	rev := f.publish(n.NodeID)
	now := time.Now().UTC()
	for i := range 2 {
		m := protocol.Metrics{Time: now.Add(time.Duration(i-1) * 10 * time.Second), Requests: 20, CPUPercent: 25, MemoryPercent: 50, Sites: []protocol.SiteMetrics{{SiteID: v.ID, Requests: 20, Errors5xx: 1, SumLatencyMS: 100, Bytes: 40}}}
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "v1", Metrics: &m}, 200, n.Token, &out)
		if out.Snapshot.Revision != rev {
			t.Fatal("wrong revision")
		}
	}
	var res []reportRow
	f.call("GET", "/api/reports?group=service&range=1h", nil, 200, "", &res)
	if len(res) != 1 || res[0].Requests != 40 || res[0].AvgLatencyMS != 5 || res[0].Bytes != 80 || res[0].Errors5xx != 2 {
		t.Fatalf("incorrect report %+v", res)
	}
	var unknownMachine []seriesPoint
	f.call("GET", "/api/metrics/series?group=machine&id=unknown-machine&range=1h", nil, 200, "", &unknownMachine)
	if unknownMachine == nil || len(unknownMachine) != 0 {
		t.Fatalf("unknown machine returned cluster samples: %+v", unknownMachine)
	}
	node, _ := load[Node](f.core.db, "node", n.NodeID)
	if node.RequestsPerSecond == nil || *node.RequestsPerSecond != 2 {
		t.Fatal("bad QPS")
	}

	f.call("PUT", "/api/retention", map[string]int{"days": 91}, 400, "", nil)
	f.call("PUT", "/api/retention", map[string]int{"days": 14}, 200, "", nil)
	ch := make(chan error, 1)
	go func() {
		resp, e := f.client.Get(f.server.URL + "/api/nodes/" + n.NodeID + "/logs?kind=access&limit=2")
		if e != nil {
			ch <- e
			return
		}
		defer resp.Body.Close()
		var rows []protocol.LogEntry
		e = json.NewDecoder(resp.Body).Decode(&rows)
		if e == nil && (len(rows) != 1 || rows[0].Status != 201) {
			e = fmt.Errorf("bad log result")
		}
		ch <- e
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := waitUntil(ctx, 5*time.Millisecond, func() (bool, error) { return f.core.nextLog(n.NodeID, false) != nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	var syncResponse protocol.SyncResponse
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "v1"}, 200, n.Token, &syncResponse)
	query := syncResponse.LogQuery
	f.core.finishLog("other", protocol.LogResult{ID: query.ID})
	if f.core.nextLog(n.NodeID, false) == nil {
		t.Fatal("log request consumed by another node")
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "v1", Logs: &protocol.LogResult{ID: query.ID, Entries: []protocol.LogEntry{{Kind: "access", Status: 201}}}}, 200, n.Token, nil)
	if e := <-ch; e != nil {
		t.Fatal(e)
	}
}
func pair(t *testing.T, domain string) (string, string) {
	t.Helper()
	return pairValidDuring(t, domain, time.Now().Add(-time.Hour), time.Now().Add(90*24*time.Hour))
}

func pairValidDuring(t *testing.T, domain string, start, end time.Time) (string, string) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if e != nil {
		t.Fatal(e)
	}
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain}, NotBefore: start, NotAfter: end, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	if ip := net.ParseIP(domain); ip != nil {
		template.DNSNames = nil
		template.IPAddresses = []net.IP{ip}
	}
	der, e := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	priv, e := x509.MarshalECPrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv}))
}
func TestCertificateBindingAndAlertDelivery(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("tls"), f.joined("plain")
	chain, key := pair(t, "tls.test")
	var cert certRecord
	raw := f.call("POST", "/api/certificates", map[string]string{"name": "tls", "chainPem": chain, "keyPem": key}, 200, "", &cert)
	if cert.IssuedAt == nil || cert.ExpiresAt.Before(*cert.IssuedAt) ||
		bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("CERTIFICATE-----")) {
		t.Fatal("admin response must include certificate dates without disclosing the PEM")
	}
	site := f.site(a.NodeID, "tls", 8100)
	site.HTTPSPort = 8443
	site.CertificateID = cert.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
	original := f.publish(a.NodeID)
	other := f.publish(b.NodeID)
	site.Name = "unpublished edit"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	newChain, newKey := pair(t, "tls.test")
	f.call("PUT", "/api/certificates/"+cert.ID, map[string]string{"chainPem": newChain, "keyPem": newKey}, 200, "", nil)
	dst, _ := load[Node](f.core.db, "node", a.NodeID)
	snap, e := revision(f.core.db, a.NodeID, dst.DesiredRevision)
	if e != nil || dst.DesiredRevision <= original || snap.Sites[0].Name != "tls" || len(snap.Certificates) != 1 || snap.Certificates[0].KeyPEM != newKey {
		t.Fatal("certificate distribution altered drafts or did not update")
	}
	unrelated, _ := load[Node](f.core.db, "node", b.NodeID)
	if unrelated.DesiredRevision != other {
		t.Fatal("unrelated worker received certificate")
	}
	var mu sync.Mutex
	hits := 0
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mu.Lock(); hits++; mu.Unlock(); w.WriteHeader(204) }))
	defer hook.Close()
	raw = f.call("PUT", "/api/notifications", map[string]any{"enabled": true, "webhookUrl": hook.URL + "/secret"}, 200, "", nil)
	if strings.Contains(string(raw), "/secret") {
		t.Fatal("webhook secret exposed")
	}
	f.core.notice("same", "tls_failed", "test", "failure")
	f.core.notice("same", "tls_failed", "test", "failure")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	e = waitUntil(ctx, 5*time.Millisecond, func() (bool, error) { v, e := history(f.core.db, "deliveries"); return len(v) == 1, e })
	if e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("duplicate delivery count %d", hits)
	}
}

func TestSharedWildcardRotationAndCertificateDeletion(t *testing.T) {
	f := newFixture(t)
	originalChain, originalKey := pair(t, "*.example.test")
	c := certRecord{
		ID: id(), Name: "shared wildcard", Status: "issued", Challenge: "dns-01",
		Domains: []string{"*.example.test"}, Email: "admin@example.test",
		ChainPEM: originalChain, KeyPEM: originalKey, ExpiresAt: time.Now().Add(90 * 24 * time.Hour),
	}
	if err := put(f.core.db, "certificate", c.ID, c); err != nil {
		t.Fatal(err)
	}
	certPath := "/api/certificates/" + c.ID
	revisions := map[string]int64{}
	workers := map[string]protocol.JoinResponse{}
	sites := map[string]protocol.Site{}
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("shared-%d", i)
		node := f.joined(name)
		site := f.site(node.NodeID, name, 8080)
		site.Domains = []string{name + ".example.test"}
		site.HTTPSPort, site.CertificateID = 8443, c.ID
		f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
		revisions[node.NodeID] = f.publish(node.NodeID)
		workers[node.NodeID], sites[node.NodeID] = node, site
	}
	f.call("DELETE", certPath, nil, 409, "", nil)
	c.ChainPEM, c.KeyPEM = pair(t, "shared-0.example.test")
	if err := f.core.installCertificate(&c); err == nil || !strings.Contains(err.Error(), "证书不覆盖") {
		t.Fatalf("rotation missing other hosts: %v", err)
	}
	for worker, before := range revisions {
		if storedNode(f, worker).DesiredRevision != before {
			t.Fatal("partial certificate rotation was not rolled back")
		}
	}
	c.ChainPEM, c.KeyPEM = pair(t, "*.example.test")
	if err := f.core.installCertificate(&c); err != nil {
		t.Fatal(err)
	}
	for worker, before := range revisions {
		n, err := load[Node](f.core.db, "node", worker)
		if err != nil || n.DesiredRevision <= before {
			t.Fatalf("worker %s did not receive a renewal revision: %v", worker, err)
		}
		snap, err := revision(f.core.db, worker, n.DesiredRevision)
		material, found := certInSnapshot(snap, c.ID)
		if err != nil || !found || material.ChainPEM != c.ChainPEM || len(snap.Sites) != 1 || snap.Sites[0].ID != sites[worker].ID {
			t.Fatalf("worker %s did not get the new PEM alongside its original site: %v", worker, err)
		}
	}
	for worker, site := range sites {
		site.HTTPSPort, site.CertificateID = 0, ""
		f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
		f.publish(worker)
	}
	// These enrolled Workers could have loaded a certificate-bearing revision without reporting it yet.
	f.call("DELETE", certPath, nil, 409, "", nil)
	for worker, identity := range workers {
		n, err := load[Node](f.core.db, "node", worker)
		if err != nil {
			t.Fatal(err)
		}
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{
			NodeID: worker, AppliedRevision: n.DesiredRevision, AttemptedRevision: n.DesiredRevision, ConfirmOnline: true,
		}, 200, identity.Token, nil)
	}
	f.call("DELETE", certPath, nil, 200, "", nil)
	f.call("GET", certPath+"/checks", nil, 404, "", nil)
	for worker, previous := range revisions {
		f.call("POST", "/api/nodes/"+worker+"/rollback", map[string]int64{"revision": previous}, 409, "", nil)
	}
}

func TestCredentialRotationAndReleaseRetries(t *testing.T) {
	f := newFixture(t)
	old := f.joined("upgrading")
	other := f.joined("other")
	_ = f.publish(old.NodeID)
	var rejoin struct{ Token string }
	f.call("POST", "/api/nodes/"+old.NodeID+"/rejoin", nil, 200, "", &rejoin)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: old.NodeID, Version: "v1"}, 200, old.Token, nil)
	var fresh protocol.JoinResponse
	f.call("POST", protocol.JoinPath, joinInput(rejoin.Token), 200, "", &fresh)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: old.NodeID}, 401, old.Token, nil)
	if old.ReleasePublicKey != fresh.ReleasePublicKey {
		t.Fatal("release trust changed on identity rotation")
	}
	release := protocol.Release{ID: id(), Version: "v2", OS: "linux", Arch: "amd64", SHA256: hash("test"), Size: 4}
	e := transaction(f.core.db, func(tx *sql.Tx) error {
		k, e := releaseKey(tx)
		if e != nil {
			return e
		}
		release.Sign([]byte(k))
		return put(tx, "release", release.ID, release)
	})
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(f.core.opts.DataDir, "releases")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, release.ID), []byte("test"), 0600); e != nil {
		t.Fatal(e)
	}
	download := protocol.ReleasePath + release.ID
	f.call("GET", download, nil, 403, fresh.Token, nil)
	assign := func() Node {
		var n Node
		f.call("POST", "/api/nodes/"+old.NodeID+"/update", map[string]string{"release_id": release.ID}, 200, "", &n)
		return n
	}
	first := assign()
	var reply protocol.SyncResponse
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: fresh.NodeID, Version: "v1"}, 200, fresh.Token, &reply)
	if reply.Release == nil || reply.Release.Verify(fresh.ReleasePublicKey) != nil || reply.UpgradeAttempt != first.UpgradeAttempt {
		t.Fatal("missing signed target or assignment identifier")
	}
	f.call("GET", download, nil, 403, other.Token, nil)
	if string(f.call("GET", download, nil, 200, fresh.Token, nil)) != "test" {
		t.Fatal("release data mismatch")
	}
	reply = protocol.SyncResponse{}
	progress := &protocol.UpgradeResult{ReleaseID: release.ID, Status: protocol.UpgradeDownloading, Attempt: first.UpgradeAttempt}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{
		NodeID: fresh.NodeID, Version: "v1", ConfirmOnline: true, Upgrade: progress,
	}, 200, fresh.Token, &reply)
	downloading, _ := load[Node](f.core.db, "node", fresh.NodeID)
	if reply.Release != nil || reply.UpgradeAttempt != first.UpgradeAttempt || downloading.UpgradeStatus != protocol.UpgradeDownloading {
		t.Fatal("the same download should report progress without repeatedly offering the package")
	}
	freshProcess := protocol.SyncRequest{NodeID: fresh.NodeID, Version: "v1"}
	f.call("POST", protocol.SyncPath, freshProcess, 200, fresh.Token, &reply)
	if reply.Release == nil || reply.UpgradeAttempt != first.UpgradeAttempt {
		t.Fatal("a restarted agent did not receive the pending package")
	}
	report := protocol.SyncRequest{NodeID: fresh.NodeID, Version: "v1", Upgrade: &protocol.UpgradeResult{ReleaseID: release.ID, Status: "failed", Error: "temporary error", Attempt: first.UpgradeAttempt}}
	f.call("POST", protocol.SyncPath, report, 200, fresh.Token, nil)
	second := assign()
	if second.UpgradeAttempt == first.UpgradeAttempt {
		t.Fatal("retry reused assignment ID")
	}
	reply = protocol.SyncResponse{}
	f.call("POST", protocol.SyncPath, report, 200, fresh.Token, &reply)
	if reply.Release == nil || reply.UpgradeAttempt != second.UpgradeAttempt {
		t.Fatal("old failure suppressed retry")
	}
	report.Version = "v2"
	report.Upgrade = &protocol.UpgradeResult{ReleaseID: release.ID, Status: "applied", Attempt: second.UpgradeAttempt}
	f.call("POST", protocol.SyncPath, report, 200, fresh.Token, nil)
	result, _ := load[Node](f.core.db, "node", fresh.NodeID)
	if result.UpgradeStatus != "applied" || result.ExpectedVersion != result.Version {
		t.Fatal("update status incorrect")
	}
	var history []upgradeHistoryEntry
	f.call("GET", "/api/nodes/"+fresh.NodeID+"/upgrades", nil, 200, "", &history)
	if len(history) != 2 || history[0].Attempt != second.UpgradeAttempt || history[0].Status != "applied" ||
		history[0].From != "v1" || history[0].Target != "v2" || history[0].StartedAt == nil ||
		history[1].Attempt != first.UpgradeAttempt || history[1].Status != "failed" || history[1].Error != "temporary error" {
		t.Fatalf("upgrade attempts or receipts missing: %+v", history)
	}
}
func TestProbeChecksPinnedCertificate(t *testing.T) {
	f := newFixture(t)
	n := f.joined("tlsprobe")
	cert, key := pair(t, "probe.test")
	tlsCert, e := tls.X509KeyPair([]byte(cert), []byte(key))
	if e != nil {
		t.Fatal(e)
	}
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	target.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	target.StartTLS()
	defer target.Close()
	_, p, _ := net.SplitHostPort(target.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	var c certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": cert, "keyPem": key}, 200, "", &c)
	site := f.site(n.NodeID, "probe", 8123)
	site.CertificateID, site.HTTPSPort = c.ID, port
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.publish(n.NodeID)
	var checks []certCheck
	f.call("POST", "/api/certificates/"+c.ID+"/check", nil, 200, "", &checks)
	if len(checks) != 1 || !checks[0].OK || checks[0].Fingerprint == "" || checks[0].Scope != "node" {
		t.Fatal("valid pinned certificate rejected")
	}
	replacement, otherKey := pair(t, "probe.test")
	f.call("PUT", "/api/certificates/"+c.ID, map[string]string{"chainPem": replacement, "keyPem": otherKey}, 200, "", nil)
	f.call("POST", "/api/certificates/"+c.ID+"/check", nil, 200, "", &checks)
	if len(checks) != 1 || checks[0].OK || checks[0].Error == "" {
		t.Fatal("old certificate still marked valid")
	}
}
