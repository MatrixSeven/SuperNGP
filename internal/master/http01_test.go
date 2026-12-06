package master

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func getAssignment(t *testing.T, f *fixture, n protocol.JoinResponse) *protocol.CertificateJob {
	t.Helper()
	var out protocol.SyncResponse
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "fixture", Capabilities: []string{protocol.HTTP01Capability}}, 200, n.Token, &out)
	if out.CertificateJob == nil {
		t.Fatal("no assigned job in worker sync")
	}
	return out.CertificateJob
}
func ackActiveConfig(t *testing.T, f *fixture, n protocol.JoinResponse, rev int64, job string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	body, _ := json.Marshal(protocol.SyncRequest{NodeID: n.NodeID, Version: "fixture", Capabilities: []string{protocol.HTTP01Capability}, AppliedRevision: rev, AttemptedRevision: rev, ActiveCertificateJob: job})
	req, e := http.NewRequestWithContext(ctx, "POST", f.server.URL+protocol.SyncPath, bytes.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Authorization", "Bearer "+n.Token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, _ := f.client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
	}()
	e = waitUntil(ctx, 5*time.Millisecond, func() (bool, error) {
		v, e := load[Node](f.core.db, "node", n.NodeID)
		return v.AppliedRevision == rev, e
	})
	cancel()
	<-done
	if e != nil {
		t.Fatal(e)
	}
}
func beginChallenge(t *testing.T, f *fixture, signer protocol.JoinResponse, job *protocol.CertificateJob, ingress []protocol.JoinResponse, domain string) protocol.CertificateChallenge {
	t.Helper()
	ch := protocol.CertificateChallenge{NodeID: signer.NodeID, Action: "present", Domain: domain, Token: "abcdefgh123", KeyAuthorization: "abcdefgh123.thumbprint"}
	uri := protocol.CertificatePath + job.ID + "/challenge"
	cx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan int, 1)
	go func() {
		b, _ := json.Marshal(ch)
		r, _ := http.NewRequestWithContext(cx, "POST", f.server.URL+uri, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+signer.Token)
		resp, e := f.client.Do(r)
		if e != nil {
			done <- 0
			return
		}
		defer resp.Body.Close()
		done <- resp.StatusCode
	}()
	for _, n := range ingress {
		var rev int64
		e := waitUntil(cx, 5*time.Millisecond, func() (bool, error) {
			node, e := load[Node](f.core.db, "node", n.NodeID)
			if e != nil || node.DesiredRevision == 0 {
				return false, e
			}
			rev = node.DesiredRevision
			snap, e := revision(f.core.db, n.NodeID, rev)
			return len(snap.Challenges) > 0, e
		})
		if e != nil {
			t.Fatal(e)
		}
		select {
		case <-done:
			t.Fatal("challenge was acknowledged before all ingress applied")
		default:
		}
		ackActiveConfig(t, f, n, rev, job.ID)
	}
	if code := <-done; code != 200 {
		t.Fatalf("challenge acknowledgment = %d", code)
	}
	return ch
}

func TestHTTPChallengeAllIngressAndCleanup(t *testing.T) {
	f := newFixture(t)
	a, b, outsider := f.joined("left"), f.joined("right"), f.joined("other")
	reportCaps(t, f, a, protocol.HTTP01Capability)
	site := f.site(a.NodeID, "acme", 8080)
	site.NodeIDs = append(site.NodeIDs, b.NodeID)
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.publish(a.NodeID)
	f.publish(b.NodeID)
	in := map[string]any{"name": "certificate", "domains": site.Domains, "email": "admin@example.test", "challenge": "http-01", "staging": true}
	var c certRecord
	f.call("POST", "/api/certificates", in, 200, "", &c)
	if c.IssuerWorkerID != a.NodeID {
		t.Fatal("wrong issuer")
	}
	j := getAssignment(t, f, a)
	if j.CertificateID != c.ID || !j.Staging || j.Email != "admin@example.test" {
		t.Fatal("incorrect job parameters")
	}
	if wrong, e := nextHTTPJob(f.core.db, b.NodeID); e != nil || wrong != nil {
		t.Fatal("issuance delegated to multiple workers")
	}
	uri := protocol.CertificatePath + j.ID
	f.call("POST", uri+"/challenge", protocol.CertificateChallenge{NodeID: b.NodeID, Action: "present", Domain: "acme.test", Token: "abcd", KeyAuthorization: "abcd.thumb"}, 403, b.Token, nil)
	f.call("POST", uri+"/challenge", protocol.CertificateChallenge{NodeID: a.NodeID, Action: "present", Domain: "other.test", Token: "abcd", KeyAuthorization: "abcd.thumb"}, 403, a.Token, nil)
	ch := beginChallenge(t, f, a, j, []protocol.JoinResponse{a, b}, "acme.test")
	before, _ := load[Node](f.core.db, "node", b.NodeID)
	f.call("POST", uri+"/challenge", ch, 200, a.Token, nil)
	after, _ := load[Node](f.core.db, "node", b.NodeID)
	if before.DesiredRevision != after.DesiredRevision {
		t.Fatal("challenge replay churned config")
	}
	ch.Action = "cleanup"
	ch.KeyAuthorization = ""
	f.call("POST", uri+"/challenge", ch, 200, a.Token, nil)
	f.call("POST", uri+"/challenge", ch, 200, a.Token, nil)
	for _, n := range []protocol.JoinResponse{a, b} {
		v, _ := load[Node](f.core.db, "node", n.NodeID)
		snap, e := revision(f.core.db, n.NodeID, v.DesiredRevision)
		if e != nil || len(snap.Challenges) != 0 || len(snap.Sites) != 1 {
			t.Fatal("challenge cleanup altered unrelated service")
		}
	}
	other, _ := load[Node](f.core.db, "node", outsider.NodeID)
	if other.DesiredRevision != 0 {
		t.Fatal("challenge secret distributed outside selected ingress")
	}
}
func TestWorkerIssuanceRenewalDistributionAndReplay(t *testing.T) {
	f := newFixture(t)
	issuer, app := f.joined("public ingress"), f.joined("application")
	reportCaps(t, f, issuer, protocol.HTTP01Capability)
	site := f.site(app.NodeID, "autotls", 8180)
	f.publish(app.NodeID)
	args := map[string]any{"email": "acme@example.test", "challenge": "http-01", "staging": true, "httpsPort": 8443, "http01NodeIds": []string{issuer.NodeID}}
	var c certRecord
	f.call("POST", "/api/services/"+site.ID+"/issue-certificate", args, 200, "", &c)
	j := getAssignment(t, f, issuer)
	path := protocol.CertificatePath + j.ID + "/result"
	wrong, key := pair(t, "different.test")
	bad := protocol.CertificateResult{NodeID: issuer.NodeID, ChainPEM: wrong, KeyPEM: key}
	f.call("POST", path, bad, 400, issuer.Token, nil)
	failed, _ := load[certRecord](f.core.db, "certificate", c.ID)
	if failed.Status != "failed" || failed.KeyPEM != "" {
		t.Fatal("invalid uploaded certificate was not recorded as a failed attempt")
	}
	f.call("POST", "/api/certificates/"+c.ID+"/renew", nil, 200, "", nil)
	j = getAssignment(t, f, issuer)
	path = protocol.CertificatePath + j.ID + "/result"
	chain, key := pair(t, site.Domains[0])
	good := protocol.CertificateResult{NodeID: issuer.NodeID, ChainPEM: chain, KeyPEM: key}
	f.call("POST", path, good, 403, app.Token, nil)
	f.call("POST", path, good, 200, issuer.Token, nil)
	installed, _ := load[certRecord](f.core.db, "certificate", c.ID)
	if installed.Status != "issued" || installed.AutoPublish != "published" || installed.KeyPEM != key {
		t.Fatal("upload did not activate site certificate")
	}
	target, _ := load[Node](f.core.db, "node", app.NodeID)
	rev := target.DesiredRevision
	snap, e := revision(f.core.db, app.NodeID, rev)
	if e != nil || len(snap.Certificates) != 1 || snap.Certificates[0].KeyPEM != key {
		t.Fatal("certificate missing on application Worker")
	}
	f.call("POST", path, good, 200, issuer.Token, nil)
	f.call("POST", path, bad, 409, issuer.Token, nil)
	replayed, _ := load[Node](f.core.db, "node", app.NodeID)
	if replayed.DesiredRevision != rev {
		t.Fatal("duplicate result republished")
	}
	renew := "/api/certificates/" + c.ID + "/renew"
	f.call("POST", renew, nil, 200, "", nil)
	f.call("POST", renew, nil, 409, "", nil)
	next := getAssignment(t, f, issuer)
	if next.ID == j.ID || next.PreviousChainPEM != chain || len(next.Domains) != 1 {
		t.Fatal("renewal did not reference previous certificate")
	}
	chain2, key2 := pair(t, site.Domains[0])
	good.ChainPEM, good.KeyPEM = chain2, key2
	f.call("POST", protocol.CertificatePath+next.ID+"/result", good, 200, issuer.Token, nil)
	target, _ = load[Node](f.core.db, "node", app.NodeID)
	if target.DesiredRevision <= rev {
		t.Fatal("renewal did not schedule a new revision")
	}
	snap, e = revision(f.core.db, app.NodeID, target.DesiredRevision)
	if e != nil || snap.Certificates[0].ChainPEM != chain2 || snap.Certificates[0].KeyPEM != key2 {
		t.Fatal("renewal used stale PEM")
	}
	// Advance the stored renewal window and let the scheduled maintenance path
	// enqueue the next job. A failed renewal must keep the previous deployed key.
	stored, _ := load[certRecord](f.core.db, "certificate", c.ID)
	stored.ExpiresAt = time.Now().Add(20 * 24 * time.Hour)
	stored.LastAttempt = time.Now().Add(-13 * time.Hour)
	if err := put(f.core.db, "certificate", stored.ID, stored); err != nil {
		t.Fatal(err)
	}
	f.core.maintenance(false)
	due, e := nextHTTPJob(f.core.db, issuer.NodeID)
	if e != nil || due == nil || due.PreviousChainPEM != chain2 {
		t.Fatalf("scheduled renewal missing: %v", e)
	}
	f.call("POST", protocol.CertificatePath+due.ID+"/result", protocol.CertificateResult{NodeID: issuer.NodeID, Error: "fixture ACME rejection"}, 200, issuer.Token, nil)
	preserved, _ := load[certRecord](f.core.db, "certificate", c.ID)
	running, _ := load[Node](f.core.db, "node", app.NodeID)
	if preserved.Status != "failed" || preserved.KeyPEM != key2 || running.DesiredRevision != target.DesiredRevision {
		t.Fatal("failed renewal changed live certificate or desired config")
	}

}
func TestHTTPJobSurvivesRestartAndExpires(t *testing.T) {
	dir := t.TempDir()
	f := fixtureAt(t, dir)
	n := f.joined("issuer")
	args := map[string]any{"name": "standalone", "domains": []string{"solo.test"}, "email": "admin@example.test", "challenge": "http-01", "staging": true, "http01NodeIds": []string{n.NodeID}}
	f.call("POST", "/api/certificates", args, 409, "", nil)
	reportCaps(t, f, n, protocol.HTTP01Capability)
	var c certRecord
	f.call("POST", "/api/certificates", args, 200, "", &c)
	first := getAssignment(t, f, n)
	f.server.Close()
	f.core.Close()
	reopened := fixtureAt(t, dir)
	j := getAssignment(t, reopened, n)
	if j.ID != first.ID {
		t.Fatal("restart created a second ACME job")
	}
	ch := beginChallenge(t, reopened, n, j, []protocol.JoinResponse{n}, "solo.test")
	if ch.Domain != "solo.test" {
		t.Fatal("standalone validation target missing")
	}
	if _, e := reopened.core.db.Exec("UPDATE http01_jobs SET deadline=0 WHERE id=?", j.ID); e != nil {
		t.Fatal(e)
	}
	reopened.core.expireHTTPJobs()
	stored, _ := load[certRecord](reopened.core.db, "certificate", c.ID)
	if stored.Status != "failed" || !strings.Contains(stored.LastError, "超时") {
		t.Fatal("deadline not recorded")
	}
	node, _ := load[Node](reopened.core.db, "node", n.NodeID)
	snap, e := revision(reopened.core.db, n.NodeID, node.DesiredRevision)
	if e != nil || len(snap.Challenges) != 0 {
		t.Fatal("expired task left a challenge listener")
	}
	chain, key := pair(t, "solo.test")
	reopened.call("POST", protocol.CertificatePath+j.ID+"/result", protocol.CertificateResult{NodeID: n.NodeID, ChainPEM: chain, KeyPEM: key}, 410, n.Token, nil)
	reopened.call("POST", "/api/certificates/"+c.ID+"/renew", nil, 200, "", nil)
	if j2 := getAssignment(t, reopened, n); j2.ID == first.ID {
		t.Fatal("expired job was reused")
	}
}
func TestProductionWorkerResultRequiresTrustedChain(t *testing.T) {
	chain, key := pair(t, "a.test")
	result := protocol.CertificateResult{ChainPEM: chain, KeyPEM: key}
	j := http01Job{CertificateJob: protocol.CertificateJob{Domains: []string{"a.test"}}}
	if e := validateIssuedMaterial(j, result); e == nil {
		t.Fatal("private self-signed chain accepted for production")
	}
	j.Staging = true
	if e := validateIssuedMaterial(j, result); e != nil {
		t.Fatal(e)
	}
	j.Domains = append(j.Domains, "b.test")
	if e := validateIssuedMaterial(j, result); e == nil {
		t.Fatal("missing SAN accepted")
	}
}
