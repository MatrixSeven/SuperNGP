package master

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func waitReceipt(t *testing.T, f *fixture, channel, state string) deliveryReceipt {
	t.Helper()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) {
		var deliveries []deliveryReceipt
		f.call("GET", "/api/deliveries", nil, 200, "", &deliveries)
		for _, r := range deliveries {
			if r.Channel == channel && r.State == state {
				return r
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("did not receive %s webhook with state %s", channel, state)
	return deliveryReceipt{}
}

func TestNotificationOutboxSurvivesRestart(t *testing.T) {
	var status atomic.Int32
	status.Store(503)
	keys := make(chan string, 4)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Idempotency-Key")
		w.WriteHeader(int(status.Load()))
	}))
	defer webhook.Close()
	dir := t.TempDir()
	f := fixtureAt(t, dir)
	f.call("PUT", "/api/notifications", map[string]any{"enabled": true, "webhookUrl": webhook.URL}, 200, "", nil)
	f.core.notice("fixture-notice", "tls_failed", "TLS abnormal", "fixture")
	first := waitReceipt(t, f, "webhook", "retrying")
	if first.Status != 503 || first.Attempt != 1 || first.NextAttemptAt == nil || first.CanRetry {
		t.Fatalf("transient failure not scheduled: %+v", first)
	}
	key := <-keys
	if key == "" {
		t.Fatal("missing receiver idempotency key")
	}
	f.server.Close()
	if err := f.core.Close(); err != nil {
		t.Fatal(err)
	}
	status.Store(204)
	f = fixtureAt(t, dir)
	if _, err := f.core.db.Exec("UPDATE notification_outbox SET next_at=0 WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	f.core.wakeNotifications()
	completed := waitReceipt(t, f, "webhook", "delivered")
	if completed.ID != first.ID || completed.EventID != first.EventID || completed.Attempt != 2 || completed.Status != 204 || <-keys != key {
		t.Fatalf("notification changed across restart: first=%+v completed=%+v", first, completed)
	}
	f.call("POST", "/api/deliveries/"+completed.ID+"/retry", nil, 409, "", nil)
}

func TestNotificationTerminalFailureCanBeRetried(t *testing.T) {
	var status atomic.Int32
	status.Store(403)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer webhook.Close()
	f := newFixture(t)
	f.call("PUT", "/api/notifications", map[string]any{"enabled": true, "webhookUrl": webhook.URL}, 200, "", nil)
	var attempted deliveryReceipt
	f.call("POST", "/api/notifications/test", map[string]string{"channel": "webhook"}, 200, "", &attempted)
	if attempted.OK || attempted.CanRetry {
		t.Fatalf("bad test receipt: %+v", attempted)
	}
	f.call("POST", "/api/deliveries/"+attempted.ID+"/retry", nil, 409, "", nil)
	f.core.notice("fixture-terminal", "tls_failed", "TLS abnormal", "fixture")
	var failed deliveryReceipt
	deadline := time.Now().Add(4 * time.Second)
	for failed.ID == "" && time.Now().Before(deadline) {
		var deliveries []deliveryReceipt
		f.call("GET", "/api/deliveries", nil, 200, "", &deliveries)
		for _, d := range deliveries {
			if d.CanRetry {
				failed = d
				break
			}
		}
		if failed.ID == "" {
			time.Sleep(15 * time.Millisecond)
		}
	}
	if failed.Status != 403 || failed.State != "failed" || failed.Attempt != 1 || !failed.CanRetry {
		t.Fatalf("permanent failure not recorded: %+v", failed)
	}
	status.Store(204)
	f.call("POST", "/api/deliveries/"+failed.ID+"/retry", nil, 200, "", nil)
	completed := waitReceipt(t, f, "webhook", "delivered")
	if completed.EventID != failed.EventID || completed.ID == failed.ID || completed.Attempt != 1 {
		t.Fatalf("manual retry did not queue same event: %+v", completed)
	}
	f.call("POST", "/api/deliveries/"+failed.ID+"/retry", nil, 409, "", nil)
}

func TestCertificateDeploymentDistinguishesRollbackAndResync(t *testing.T) {
	f := newFixture(t)
	nodeID := f.joined("tls-deploy").NodeID
	chain, key := pair(t, "deploy.test")
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	var site protocol.Site
	f.call("POST", "/api/services", protocol.Site{Name: "deploy", Enabled: true, Domains: []string{"deploy.test"}, HTTPSPort: 12443,
		CertificateID: cert.ID, NodeIDs: []string{nodeID}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:9000"}}}, 200, "", &site)
	rows := func() certificateDeployment {
		var out []certificateDeployment
		raw := f.call("GET", "/api/certificates/"+cert.ID+"/deployments", nil, 200, "", &out)
		if len(out) != 1 || strings.Contains(string(raw), "BEGIN ") {
			t.Fatalf("unexpected certificate deployment projection: %s", raw)
		}
		return out[0]
	}
	if got := rows(); got.State != "draft" || got.TargetFingerprint == "" {
		t.Fatalf("unexpected draft: %+v", got)
	}
	oldRevision := f.publish(nodeID)
	node, err := load[Node](f.core.db, "node", nodeID)
	if err != nil {
		t.Fatal(err)
	}
	node.AppliedRevision = oldRevision
	if err := put(f.core.db, "node", nodeID, node); err != nil {
		t.Fatal(err)
	}
	oldFP := rows().AppliedFingerprint
	newChain, newKey := pair(t, "deploy.test")
	f.call("PUT", "/api/certificates/"+cert.ID, map[string]string{"chainPem": newChain, "keyPem": newKey}, 200, "", nil)
	if got := rows(); got.State != "pending" || got.AppliedFingerprint != oldFP || got.DesiredFingerprint == oldFP {
		t.Fatalf("expected old live keypair and newer target: %+v", got)
	}
	f.call("POST", "/api/nodes/"+nodeID+"/rollback", map[string]int64{"revision": oldRevision}, 200, "", nil)
	if got := rows(); got.State != "outdated" || got.AppliedFingerprint != got.DesiredFingerprint {
		t.Fatalf("rollback still claims current certificate: %+v", got)
	}
	var outcome struct{ Updated int }
	f.call("POST", "/api/certificates/"+cert.ID+"/sync", nil, 200, "", &outcome)
	if got := rows(); outcome.Updated != 1 || got.State != "pending" || got.DesiredFingerprint != got.TargetFingerprint {
		t.Fatalf("refresh did not queue issued certificate: %+v", got)
	}
	f.call("POST", "/api/certificates/"+cert.ID+"/sync", nil, 200, "", &outcome)
	if outcome.Updated != 0 {
		t.Fatal("certificate resend duplicated an already queued revision")
	}
}
