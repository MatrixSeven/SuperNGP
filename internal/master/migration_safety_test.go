package master

import (
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func migrationTestPort(t *testing.T) int {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	}))
	t.Cleanup(server.Close)
	_, text, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(text)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func publicationAck(f *fixture, node protocol.JoinResponse, rev int64, capabilities ...string) {
	f.t.Helper()
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, AppliedRevision: rev,
		AttemptedRevision: rev, ConfirmOnline: true, Capabilities: capabilities}, 200, node.Token, nil)
}

func TestMigrationRetirementChecksCurrentDestinationAndSourceReceipt(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("source"), f.joined("target")
	site := f.site(a.NodeID, "move", migrationTestPort(t))
	start, empty := f.publish(a.NodeID), f.publish(b.NodeID)
	publicationAck(f, a, start)
	publicationAck(f, b, empty)
	var m migration
	f.call("POST", "/api/migrations", map[string]any{"sourceId": a.NodeID, "targetId": b.NodeID, "allowLocalUpstreams": true}, 200, "", &m)
	path := "/api/migrations/" + m.ID
	publicationAck(f, b, m.TargetRevision)
	f.call("POST", path+"/verify", nil, 200, "", nil)
	f.call("POST", path+"/commit", nil, 200, "", nil)
	f.call("POST", "/api/nodes/"+b.NodeID+"/rollback", map[string]int64{"revision": empty}, 200, "", nil)
	publicationAck(f, b, storedNode(f, b.NodeID).DesiredRevision)
	f.call("POST", path+"/retire", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 409, "", nil)

	service := "/api/services/" + site.ID
	f.call("GET", service, nil, 200, "", &site)
	site.Enabled = false
	f.call("PUT", service, site, 200, "", &site)
	publicationAck(f, b, f.publish(b.NodeID))
	f.call("POST", path+"/retire", nil, 409, "", nil)
	site.Enabled, site.Routes[0].Target = true, "http://127.0.0.1:9011"
	f.call("PUT", service, site, 200, "", &site)
	updated := f.publish(b.NodeID)
	publicationAck(f, b, updated)
	f.call("POST", path+"/retire", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 200, "", &m)
	if m.Status != "committed" || m.TargetRevision != updated {
		t.Fatalf("reverification lost migration protection: %+v", m)
	}
	dst := storedNode(f, b.NodeID)
	dst.LastSeen = time.Now().Add(-5 * time.Minute)
	if err := put(f.core.db, "node", dst.ID, dst); err != nil {
		t.Fatal(err)
	}
	f.call("POST", path+"/retire", nil, 409, "", nil)
	if storedNode(f, a.NodeID).DesiredRevision != start {
		t.Fatal("a rejected retirement changed the source")
	}
	publicationAck(f, b, updated)
	f.call("POST", path+"/retire", nil, 200, "", &m)
	if m.RetirementRevision <= start || m.SourceConfirmed {
		t.Fatal("retirement request is not a receipt")
	}
	publicationAck(f, a, m.RetirementRevision)
	var rows []migration
	f.call("GET", "/api/migrations", nil, 200, "", &rows)
	if len(rows) != 1 || !rows[0].SourceConfirmed {
		t.Fatalf("missing withdrawal confirmation: %+v", rows)
	}
}

func TestMigrationOnlyCarriesActiveDomainReceipts(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("ingress-a"), f.joined("ingress-b")
	site := f.site(a.NodeID, "guarded", migrationTestPort(t))
	ack := func(n protocol.JoinResponse, rev int64) { publicationAck(f, n, rev, protocol.IPBlacklistCapability) }
	ack(a, f.publish(a.NodeID))
	ack(b, f.publish(b.NodeID))
	add := func(cidr, node string) blacklistRule {
		input := map[string]any{"cidr": cidr}
		if node == "" {
			input["siteId"], input["domain"] = site.ID, site.Domains[0]
		} else {
			input["nodeIds"] = []string{node}
		}
		var out struct{ Rule blacklistRule }
		f.call("POST", "/api/blacklist", input, 200, "", &out)
		return out.Rule
	}
	rule := add("192.0.2.1", "")
	expired := add("192.0.2.2", "")
	add("192.0.2.3", a.NodeID)
	own := add("192.0.2.4", b.NodeID)
	var sent struct{ Revisions map[string]int64 }
	f.call("POST", "/api/blacklist/publish", map[string]any{"nodeIds": []string{a.NodeID, b.NodeID}}, 200, "", &sent)
	ack(a, sent.Revisions[a.NodeID])
	ack(b, sent.Revisions[b.NodeID])
	now := time.Now().Add(-time.Minute)
	expired.ExpiresAt = &now
	if err := put(f.core.db, blacklistKind, expired.ID, expired); err != nil {
		t.Fatal(err)
	}
	add("192.0.2.5", "")
	f.call("PUT", "/api/blacklist/"+rule.ID, map[string]any{"cidr": "192.0.2.6", "domain": site.Domains[0], "siteId": site.ID}, 200, "", nil)
	var m migration
	f.call("POST", "/api/migrations", map[string]any{"sourceId": a.NodeID, "targetId": b.NodeID, "allowLocalUpstreams": true}, 200, "", &m)
	if len(m.DomainRules) != 1 || m.DomainRules[0].Matched || m.DomainRules[0].BlockedSource != rule.BlockedSource {
		t.Fatalf("bad pending comparison: %+v", m.DomainRules)
	}
	target, err := revision(f.core.db, b.NodeID, m.TargetRevision)
	if err != nil || len(target.BlockedSources) != 2 || !slices.Contains(target.BlockedSources, rule.BlockedSource) || !slices.Contains(target.BlockedSources, own.BlockedSource) {
		t.Fatalf("wrong staged scope: %+v %v", target.BlockedSources, err)
	}
	ack(b, m.TargetRevision)
	var rows []migration
	f.call("GET", "/api/migrations", nil, 200, "", &rows)
	if len(rows) != 1 || len(rows[0].DomainRules) != 1 || !rows[0].DomainRules[0].Matched {
		t.Fatalf("missing policy receipt: %+v", rows)
	}
	path := "/api/migrations/" + m.ID
	f.call("POST", path+"/verify", nil, 200, "", nil)
	f.call("POST", path+"/commit", nil, 200, "", nil)
	f.call("POST", "/api/blacklist/publish", map[string]any{"nodeIds": []string{b.NodeID}}, 200, "", &sent)
	ack(b, sent.Revisions[b.NodeID])
	f.call("POST", path+"/retire", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 409, "", nil)
}

func TestMigrationDomainRuleUsesTheEnabledHost(t *testing.T) {
	s := protocol.Site{ID: "shop", Enabled: true, Domains: []string{"*.shop.test", "api.shop.test"}, DisabledDomains: []string{"*.shop.test"}}
	snap := protocol.Snapshot{Sites: []protocol.Site{s}}
	for host, want := range map[string]bool{"www.shop.test": false, "api.shop.test": true, "*.shop.test": true, "other.test": false} {
		if ruleApplies(snap, protocol.BlockedSource{SiteID: s.ID, Domain: host}) != want {
			t.Errorf("unexpected blacklist scope for %s", host)
		}
	}
	snap.Sites[0].DisabledDomains = []string{"api.shop.test"}
	if ruleApplies(snap, protocol.BlockedSource{SiteID: s.ID, Domain: "api.shop.test"}) {
		t.Fatal("a disabled exact name fell through to the active wildcard")
	}
}

func TestMigrationAcceptsOnlyEquivalentCertificateRotation(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("old"), f.joined("new")
	site := f.site(b.NodeID, "secure", 8089)
	chain, key := pair(t, site.Domains[0])
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	site.HTTPSPort, site.CertificateID = 8443, cert.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	m := migration{ID: id(), SourceID: a.NodeID, TargetID: b.NodeID, SiteIDs: []string{site.ID}, Status: "committed", TargetRevision: f.publish(b.NodeID), VerifiedAt: time.Now(), VerifiedAddress: "127.0.0.1"}
	chain, key = pair(t, site.Domains[0])
	f.call("PUT", "/api/certificates/"+cert.ID, map[string]string{"chainPem": chain, "keyPem": key}, 200, "", nil)
	n := storedNode(f, b.NodeID)
	if n.DesiredRevision == m.TargetRevision {
		t.Fatal("rotation did not reach destination")
	}
	publicationAck(f, b, n.DesiredRevision)
	if _, _, err := checkCommitted(f.core.db, m, false); err != nil {
		t.Fatal(err)
	}
	current, err := revision(f.core.db, n.ID, n.DesiredRevision)
	if err != nil {
		t.Fatal(err)
	}
	current.Sites[0].DisabledDomains = []string{site.Domains[0]}
	if err := transaction(f.core.db, func(tx *sql.Tx) error { return saveRevision(tx, &n, current) }); err != nil {
		t.Fatal(err)
	}
	publicationAck(f, b, n.DesiredRevision, protocol.DomainStateCapability)
	if _, _, err := checkCommitted(f.core.db, m, true); err == nil {
		t.Fatal("allowed re-verification with the moved domain disabled")
	}
}
