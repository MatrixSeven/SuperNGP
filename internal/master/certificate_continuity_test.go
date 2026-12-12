package master

import (
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

func TestCertificateSyncDefersRecoveringNodes(t *testing.T) {
	f := newFixture(t)
	active, revoked, waiting := f.joined("active"), f.joined("revoked"), f.joined("waiting")
	chain, key := pair(t, "demo.test")
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	site := f.site(active.NodeID, "demo", 8100)
	site.NodeIDs = []string{active.NodeID, revoked.NodeID, waiting.NodeID}
	site.HTTPSPort, site.CertificateID = 8443, cert.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
	before := map[string]int64{}
	for _, node := range site.NodeIDs {
		before[node] = f.publish(node)
	}
	if err := f.core.beginRestore("sync"); err != nil {
		t.Fatal(err)
	}
	f.authenticate(legacyConsoleUser)
	nodePath := "/api/nodes/" + revoked.NodeID
	f.call("POST", nodePath+"/recover/revoke", nil, 200, "", nil)
	reconcile := func(n protocol.JoinResponse) protocol.Certificate {
		v := before[n.NodeID]
		receipt(f, n, v, v, v, "")
		authorized := authorizeRestore(f, n.NodeID, 200)
		snap := receipt(f, n, v, v, v, "").Snapshot
		if snap == nil || snap.Revision != authorized.DesiredRevision || len(snap.Certificates) != 1 {
			t.Fatal("bad recovery snapshot")
		}
		v = snap.Revision
		receipt(f, n, v, v, v, "")
		if storedNode(f, n.NodeID).recovering() {
			t.Fatal("recovery incomplete")
		}
		return snap.Certificates[0]
	}
	reconcile(active)
	prev := storedNode(f, active.NodeID).DesiredRevision
	chain, key = pair(t, "demo.test")
	path := "/api/certificates/" + cert.ID
	f.call("PUT", path, map[string]string{"chainPem": chain, "keyPem": key}, 200, "", nil)
	var deployments []certificateDeployment
	f.call("GET", path+"/deployments", nil, 200, "", &deployments)
	if len(deployments) != 3 {
		t.Fatal(deployments)
	}
	for _, row := range deployments {
		if row.NodeID == active.NodeID {
			if row.DesiredRevision <= prev || row.TargetFingerprint != row.DesiredFingerprint {
				t.Fatalf("active %+v", row)
			}
		} else if row.State != "deferred" || row.DesiredRevision != before[row.NodeID] {
			t.Fatalf("deferred %+v", row)
		}
	}
	var sync struct {
		Deferred  []string
		Revisions map[string]int64
	}
	f.call("POST", path+"/sync", nil, 200, "", &sync)
	if len(sync.Deferred) != 2 || len(sync.Revisions) != 1 {
		t.Fatal(sync)
	}
	var rot struct{ Token string }
	f.call("POST", nodePath+"/rejoin", nil, 200, "", &rot)
	var newAuth protocol.JoinResponse
	f.call("POST", protocol.JoinPath, joinInput(rot.Token), 200, "", &newAuth)
	if fresh := reconcile(newAuth); fresh.ChainPEM != chain || fresh.KeyPEM != key {
		t.Fatal("rejoined machine received older certificate")
	}
	f.call("POST", "/api/nodes/"+waiting.NodeID+"/recover/revoke", nil, 200, "", nil)
	retire := "/api/nodes/" + waiting.NodeID + "/retire"
	f.call("POST", retire, map[string]bool{"localUninstalled": true}, 409, "", nil)
	site.NodeIDs = site.NodeIDs[:2]
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", retire, nil, 409, "", nil)
	f.call("POST", retire, map[string]bool{"localUninstalled": true}, 200, "", nil)
	f.call("POST", "/api/nodes/"+waiting.NodeID+"/rejoin", nil, 409, "", nil)
}

func TestHTTPIngressSkipsConfirmedExitKeepsRollout(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("old"), f.joined("current")
	site := f.site(a.NodeID, "cert", 8100)
	ack := func(n protocol.JoinResponse, rev int64) {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, ConfirmOnline: true, AppliedRevision: rev, AttemptedRevision: rev, Capabilities: []string{protocol.DetachCapability, protocol.HTTP01Capability}}, 200, n.Token, nil)
	}
	ack(a, f.publish(a.NodeID))
	site.NodeIDs = []string{b.NodeID}
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	ack(b, f.publish(b.NodeID))
	preview := func() []string {
		var data map[string][]string
		f.call("POST", "/api/certificates/http01-ingress", map[string]any{"domains": site.Domains, "siteId": site.ID}, 200, "", &data)
		return data[site.Domains[0]]
	}
	if rows := preview(); !slices.Contains(rows, "old") || !slices.Contains(rows, "current") {
		t.Fatalf("rollout %v", rows)
	}
	f.call("POST", "/api/nodes/"+a.NodeID+"/detach", nil, 200, "", nil)
	f.call("POST", protocol.DetachPath, nil, 200, a.Token, nil)
	if rows := preview(); !slices.Equal(rows, []string{"current"}) {
		t.Fatalf("exit %v", rows)
	}
	issue := "/api/services/" + site.ID + "/issue-certificate"
	f.call("POST", issue, map[string]any{"challenge": "http-01", "staging": true, "http01NodeIds": []string{a.NodeID}}, 409, "", nil)
	f.call("POST", issue, map[string]any{"challenge": "http-01", "staging": true}, 200, "", nil)
}
