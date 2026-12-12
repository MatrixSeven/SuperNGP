package master

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestDispatchBlocksExpiredTargetButAllowsRenewalAndReplacement(t *testing.T) {
	f := newFixture(t)
	n := f.joined("deferred")
	site := f.site(n.NodeID, "deferred", 8080)
	host := site.Domains[0]
	chain, key := pair(t, host)
	var c certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &c)
	site.CertificateID, site.HTTPSPort = c.ID, 8443
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	good := f.publish(n.NodeID)
	publicationAck(f, n, good)
	node := storedNode(f, n.NodeID)
	pending, err := revision(f.core.db, n.NodeID, good)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	pending.Certificates[0].ChainPEM, pending.Certificates[0].KeyPEM = pairValidDuring(t, host, now.Add(-2*time.Hour), now.Add(-time.Hour))
	if err := transaction(f.core.db, func(tx *sql.Tx) error { return saveRevision(tx, &node, pending) }); err != nil {
		t.Fatal(err)
	}
	heartbeat := func(applied int64) *protocol.Snapshot {
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, ConfirmOnline: true,
			AppliedRevision: applied, AttemptedRevision: applied, Capabilities: []string{protocol.HTTP01Capability}}, 200, n.Token, &out)
		return out.Snapshot
	}
	expired := node.DesiredRevision
	if heartbeat(good) != nil {
		t.Fatal("expired target delivered")
	}
	node = storedNode(f, n.NodeID)
	if node.AppliedRevision != good || node.AttemptedRevision != expired || !strings.Contains(node.ApplyError, "有效期") {
		t.Fatal("deferred delivery did not retain the current version and report a failure")
	}

	// An already deployed certificate may itself expire. Permit only the
	// verification token to change, never a switch back to expired material.
	ch := protocol.Challenge{Domain: host, Token: "abcdefgh123", KeyAuthorization: "abcdefgh123.thumbprint"}
	challenge := func(add bool) {
		if err := transaction(f.core.db, func(tx *sql.Tx) error { return writeChallenge(tx, []string{n.NodeID}, ch, add) }); err != nil {
			t.Fatal(err)
		}
	}
	challenge(true)
	if heartbeat(good) != nil {
		t.Fatal("challenge enabled a switch to expired material")
	}
	setup := heartbeat(expired)
	if setup == nil || len(setup.Challenges) != 1 {
		t.Fatal("renewal setup blocked")
	}
	challenge(false)
	cleanup := heartbeat(setup.Revision)
	if cleanup == nil || len(cleanup.Challenges) != 0 {
		t.Fatal("renewal cleanup blocked")
	}
	fresh, freshKey := pair(t, host)
	f.call("PUT", "/api/certificates/"+c.ID, map[string]string{"chainPem": fresh, "keyPem": freshKey}, 200, "", nil)
	replacement := heartbeat(cleanup.Revision)
	if replacement == nil || replacement.Certificates[0].ChainPEM != fresh || storedNode(f, n.NodeID).ApplyError != "" {
		t.Fatal("fresh material not sent after deferred deployment")
	}
}

func TestRollbackChecksFrozenCertificateAndRecoveryUsesCurrentIdentity(t *testing.T) {
	f := newFixture(t)
	n := f.joined("tls")
	site := f.site(n.NodeID, "historical", 8080)
	host := site.Domains[0]
	chain, key := pair(t, host)
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	site.CertificateID, site.HTTPSPort = cert.ID, 8443
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	snap, err := build(f.core.db, n.NodeID, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expired, oldKey := pairValidDuring(t, host, now.Add(-2*time.Hour), now.Add(-time.Hour))
	future, nextKey := pairValidDuring(t, host, now.Add(time.Hour), now.Add(2*time.Hour))
	wrong, otherKey := pair(t, "unrelated.test")
	node := storedNode(f, n.NodeID)
	var invalid []int64
	for _, pair := range [][2]string{{expired, oldKey}, {future, nextKey}, {wrong, otherKey}, {chain, otherKey}} {
		snap.Certificates[0].ChainPEM, snap.Certificates[0].KeyPEM = pair[0], pair[1]
		if err = transaction(f.core.db, func(tx *sql.Tx) error { return saveRevision(tx, &node, snap) }); err != nil {
			t.Fatal(err)
		}
		invalid = append(invalid, node.DesiredRevision)
	}
	good := f.publish(n.NodeID)
	publicationAck(f, n, good)
	for _, rev := range invalid {
		f.call("POST", "/api/nodes/"+n.NodeID+"/rollback", map[string]int64{"revision": rev}, 409, "", nil)
		if storedNode(f, n.NodeID).DesiredRevision != good {
			t.Fatal("bad certificate changed target revision")
		}
	}
	var rows []struct {
		Revision             int64
		CertificateExpiresAt time.Time
		CertificateError     string
	}
	body := f.call("GET", "/api/nodes/"+n.NodeID+"/revisions", nil, 200, "", &rows)
	if strings.Contains(string(body), "BEGIN ") || len(rows) != 5 || rows[0].CertificateExpiresAt.Before(now) || rows[4].CertificateError == "" || !rows[4].CertificateExpiresAt.Before(now) {
		t.Fatal("missing expiration status or leaked key material")
	}

	// Simulate a backup whose active certificate expired and a later rotation
	// while this node was still isolated by the recovery gate.
	node = storedNode(f, n.NodeID)
	node.DesiredRevision = invalid[0]
	if err = armRecovery(f.core.db, &node, "test"); err != nil {
		t.Fatal(err)
	}
	if err = put(f.core.db, "node", node.ID, node); err != nil {
		t.Fatal(err)
	}
	receipt(f, n, good, good, good, "")
	cert.ChainPEM, cert.KeyPEM = expired, oldKey
	if err = put(f.core.db, "certificate", cert.ID, cert); err != nil {
		t.Fatal(err)
	}
	authorizeRestore(f, n.NodeID, 409)
	cert.ChainPEM, cert.KeyPEM = chain, key
	if err = put(f.core.db, "certificate", cert.ID, cert); err != nil {
		t.Fatal(err)
	}
	authorizeRestore(f, n.NodeID, 200)
	out := receipt(f, n, good, good, good, "")
	if out.Snapshot == nil || len(out.Snapshot.Certificates) != 1 || out.Snapshot.Certificates[0].KeyPEM != key {
		t.Fatal("recovery did not send the validated current material")
	}
}
