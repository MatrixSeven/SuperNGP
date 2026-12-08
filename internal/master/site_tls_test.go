package master

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestIssuedSitePublishesOnlyRequestedSite(t *testing.T) {
	f := newFixture(t)
	node := f.joined("target").NodeID
	site := f.site(node, "autotls", 18081)
	untouched := f.site(node, "sibling", 18082)
	initial := f.publish(node)
	untouched.Routes[0].Target = "http://127.0.0.1:9099"
	f.call("PUT", "/api/services/"+untouched.ID, untouched, 200, "", nil)

	var certificate certRecord
	chain, key := pair(t, site.Domains[0])
	certificate = certRecord{ID: id(), SiteID: site.ID, Status: "issuing", AutoPublish: "pending", ChainPEM: chain, KeyPEM: key}
	for _, entry := range []struct {
		kind, id string
		value    any
	}{
		{"certificate", certificate.ID, certificate},
		{"site-tls-current", site.ID, certificate.ID},
		{"site-tls-plan", certificate.ID, siteTLSPlan{Fingerprint: siteFingerprint(site), HTTPSPort: 18443, RedirectHTTPS: true}},
	} {
		if err := put(f.core.db, entry.kind, entry.id, entry.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.core.installCertificate(&certificate); err != nil {
		t.Fatal(err)
	}
	n, err := load[Node](f.core.db, "node", node)
	if err != nil || n.DesiredRevision <= initial || certificate.AutoPublish != "published" {
		t.Fatalf("certificate did not publish: %v %s %s", err, certificate.AutoPublish, certificate.AutoPublishError)
	}
	snap, err := revision(f.core.db, node, n.DesiredRevision)
	if err != nil || len(snap.Certificates) != 1 || snap.Certificates[0].ID != certificate.ID || len(snap.Sites) != 2 {
		t.Fatalf("unexpected site snapshot: %v", err)
	}
	for _, siteInSnapshot := range snap.Sites {
		if siteInSnapshot.ID == site.ID && (siteInSnapshot.HTTPSPort != 18443 || !siteInSnapshot.RedirectHTTPS) {
			t.Fatalf("site TLS plan missing: %+v", siteInSnapshot)
		}
		if siteInSnapshot.ID == untouched.ID && siteInSnapshot.Routes[0].Target == untouched.Routes[0].Target {
			t.Fatal("automatic TLS also activated an unrelated draft")
		}
	}
	// A concurrent recovery pass after the first confirmation is idempotent.
	certificate.AutoPublish = "pending"
	f.core.publishIssuedSite(&certificate)
	rechecked, err := load[Node](f.core.db, "node", node)
	if err != nil || rechecked.DesiredRevision != n.DesiredRevision || certificate.AutoPublish != "published" {
		t.Fatal("automatic TLS repeated or overwrote a completed publish")
	}
}

func TestSSLMonitorAndNotificationReceipt(t *testing.T) {
	f := newFixture(t)
	received := make(chan alertEvent, 8)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev alertEvent
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&ev) != nil {
			w.WriteHeader(400)
			return
		}
		received <- ev
		w.WriteHeader(204)
	}))
	defer webhook.Close()
	f.call("PUT", "/api/notifications", map[string]any{"enabled": true, "webhookUrl": webhook.URL}, 200, "", nil)
	var receipt deliveryReceipt
	f.call("POST", "/api/notifications/test", map[string]string{"channel": "webhook"}, 200, "", &receipt)
	if !receipt.OK || receipt.Status != 204 || receipt.Channel != "webhook" || receipt.ID == "" {
		t.Fatalf("unexpected receipt %+v", receipt)
	}

	chain, key := pair(t, "local.test")
	pair, err := tls.X509KeyPair([]byte(chain), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	tlsEndpoint := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	tlsEndpoint.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	tlsEndpoint.StartTLS()
	defer tlsEndpoint.Close()
	host, port, _ := net.SplitHostPort(tlsEndpoint.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	var monitor sslMonitor
	f.call("POST", "/api/ssl-monitors", sslMonitorConfig{Name: "standalone", Host: host, Port: n, WarningDays: 120, Enabled: true}, 200, "", &monitor)
	f.call("POST", "/api/ssl-monitors/"+monitor.ID+"/check", nil, 200, "", &monitor)
	if monitor.Status != "expiring" || monitor.Verified || monitor.IssuedAt == nil || monitor.ExpiresAt.IsZero() || monitor.Issuer == "" || monitor.LastError == "" {
		t.Fatalf("TLS diagnostics did not distinguish time and trust: %+v", monitor)
	}
	seen := map[string]bool{}
	timer := time.After(2 * time.Second)
	for !seen["notification_test"] || !seen["cert_expiring"] || !seen["tls_failed"] {
		select {
		case ev := <-received:
			seen[ev.Type] = true
		case <-timer:
			t.Fatalf("missing actual Webhook deliveries: %v", seen)
		}
	}
	if sslStatus(sslMonitor{ExpiresAt: time.Now().Add(-time.Hour)}, time.Now()) != "expired" {
		t.Fatal("an expired certificate must be distinguishable from an invalid chain")
	}
}

func TestImportServiceSSLMonitorsPreservesExistingEntries(t *testing.T) {
	f := newFixture(t)
	n := f.joined("ssl ingress")
	site := f.site(n.NodeID, "managed", 8080)
	chain, key := pair(t, "*.example.test")
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	site.Domains = []string{"test.example.test", "already.example.test", "*.example.test"}
	site.HTTPSPort, site.CertificateID = 8443, cert.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.site(n.NodeID, "http-only", 8081)
	f.call("POST", "/api/ssl-monitors", sslMonitorConfig{
		Name: "custom", Host: "already.example.test", Port: 8443, WarningDays: 12, Enabled: false,
	}, 200, "", nil)
	var result map[string]int
	const endpoint = "/api/ssl-monitors/import-services"
	f.call("POST", endpoint, nil, 200, "", &result)
	if result["added"] != 1 || result["existing"] != 1 || result["skippedWildcard"] != 1 {
		t.Fatalf("unexpected import results %+v", result)
	}
	f.call("POST", endpoint, nil, 200, "", &result)
	if result["added"] != 0 || result["existing"] != 2 {
		t.Fatalf("repeated import is not idempotent: %+v", result)
	}
	var monitors []sslMonitor
	f.call("GET", "/api/ssl-monitors", nil, 200, "", &monitors)
	if len(monitors) != 2 || monitors[0].Enabled || monitors[0].WarningDays != 12 ||
		!monitors[1].Enabled || monitors[1].WarningDays != 30 || monitors[1].Port != 8443 {
		t.Fatalf("unexpected monitor configuration %+v", monitors)
	}
}

func TestBatchDeleteSSLMonitorsIsAtomicAndScoped(t *testing.T) {
	f := newFixture(t)
	create := func(host string) sslMonitor {
		t.Helper()
		var monitor sslMonitor
		f.call("POST", "/api/ssl-monitors", sslMonitorConfig{Host: host, Enabled: true}, 200, "", &monitor)
		return monitor
	}
	first := create("first.test")
	second := create("second.test")
	keep := create("keep.test")

	path := "/api/ssl-monitors/batch-delete"
	f.call("POST", path, map[string][]string{"ids": {}}, 400, "", nil)
	f.call("POST", path, map[string][]string{"ids": {first.ID, ""}}, 400, "", nil)
	var rows []sslMonitor
	f.call("GET", "/api/ssl-monitors", nil, 200, "", &rows)
	if len(rows) != 3 {
		t.Fatalf("invalid batch committed a partial delete: %+v", rows)
	}

	var result map[string]int
	selection := map[string][]string{"ids": {first.ID, second.ID, first.ID}}
	f.call("POST", path, selection, 200, "", &result)
	if result["deleted"] != 2 {
		t.Fatalf("unexpected deletion count: %v", result)
	}
	f.call("POST", path, selection, 200, "", &result)
	if result["deleted"] != 0 {
		t.Fatalf("repeat deletion should be harmless: %v", result)
	}
	f.call("GET", "/api/ssl-monitors", nil, 200, "", &rows)
	if len(rows) != 1 || rows[0].ID != keep.ID {
		t.Fatalf("unexpected remaining monitors: %+v", rows)
	}
}
