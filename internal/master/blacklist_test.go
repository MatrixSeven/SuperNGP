package master

import (
	"slices"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestBlacklistSelectivePublicationAndRevocation(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.example.test"
	a, b := f.joined("Worker A"), f.joined("Worker B")
	var site protocol.Site
	f.call("POST", "/api/services", protocol.Site{Name: "入口", Enabled: true, HTTPPort: 8088,
		Domains: []string{"control.example.test", "one.example.test", "two.example.test"},
		NodeIDs: []string{a.NodeID, b.NodeID}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:8000"}}}, 200, "", &site)
	baseA, baseB := f.publish(a.NodeID), f.publish(b.NodeID)
	ack := func(n protocol.JoinResponse, rev int64, capabilities []string) {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: rev,
			AttemptedRevision: rev, Capabilities: capabilities, ConfirmOnline: true}, 200, n.Token, nil)
	}
	capabilities := []string{protocol.IPBlacklistCapability}
	ack(a, baseA, capabilities)
	ack(b, baseB, nil)
	site.Routes[0].Target = "http://127.0.0.1:8001"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "192.0.2.241", "siteId": site.ID, "domain": "control.example.test"}, 400, "", nil)
	var out struct {
		Rule      blacklistRule
		Revisions map[string]int64
	}
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "192.0.2.241", "siteId": site.ID, "domain": "one.example.test"}, 200, "", &out)
	domainRule := out.Rule
	if domainRule.CIDR != "192.0.2.241/32" || len(out.Revisions) != 0 {
		t.Fatalf("draft should be normalized and unpublished: %+v", out)
	}
	f.call("POST", "/api/blacklist/publish", map[string]any{"ruleIds": []string{domainRule.ID}, "nodeIds": []string{a.NodeID, b.NodeID}}, 409, "", nil)
	if storedNode(f, a.NodeID).DesiredRevision != baseA {
		t.Fatal("unsupported Worker must roll back all changes in the batch")
	}
	f.call("POST", "/api/blacklist/publish", map[string]any{"ruleIds": []string{domainRule.ID}, "nodeIds": []string{a.NodeID}}, 200, "", &out)
	domainRev := out.Revisions[a.NodeID]
	if domainRev <= baseA || storedNode(f, b.NodeID).DesiredRevision != baseB {
		t.Fatal("the selected rule must publish only to Worker A")
	}
	snap, err := revision(f.core.db, a.NodeID, domainRev)
	if err != nil || !slices.Equal(snap.BlockedSources, []protocol.BlockedSource{domainRule.BlockedSource}) ||
		snap.Sites[0].Routes[0].Target != "http://127.0.0.1:8000" || !slices.Contains(snap.BlacklistExemptHosts, "control.example.test") {
		t.Fatalf("blacklist-only publish changed unrelated fields: %+v, %v", snap, err)
	}
	var catalog struct{ Rules []blacklistRow }
	state := func(want string) {
		t.Helper()
		f.call("GET", "/api/blacklist", nil, 200, "", &catalog)
		if len(catalog.Rules) == 0 || catalog.Rules[0].Nodes[a.NodeID].State != want {
			t.Fatalf("expected %s status, got %+v", want, catalog.Rules)
		}
	}
	state("queued")
	ack(a, domainRev, capabilities)
	state("applied")
	out.Rule = blacklistRule{}
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "2001:db8:1::5", "nodeIds": []string{a.NodeID}, "publishNodeIds": []string{a.NodeID}}, 200, "", &out)
	globalRule := out.Rule
	fullRev := f.publish(a.NodeID)
	snap, err = revision(f.core.db, a.NodeID, fullRev)
	if err != nil || len(snap.BlockedSources) != 2 || blockedSource(snap, globalRule.ID) != globalRule.BlockedSource {
		t.Fatalf("full service publication lost active blacklist rules: %+v, %v", snap.BlockedSources, err)
	}
	var preview struct{ Config, AppliedConfig string }
	f.call("GET", "/api/nodes/"+a.NodeID+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "control.example.test 0;") {
		t.Fatal("the full configuration preview lost the control domain exemption")
	}
	ack(a, fullRev, capabilities)
	f.call("DELETE", "/api/blacklist/"+domainRule.ID, nil, 200, "", &out)
	removed := out.Revisions[a.NodeID]
	if removed <= fullRev {
		t.Fatal("delete must queue blacklist-only revocation")
	}
	f.call("GET", "/api/blacklist", nil, 200, "", &catalog)
	if len(catalog.Rules) != 2 || !catalog.Rules[1].Deleted || catalog.Rules[1].Nodes[a.NodeID].State != "removing" {
		t.Fatalf("revoked rule must remain visible until acknowledged: %+v", catalog.Rules)
	}
	ack(a, removed, capabilities)
	f.call("GET", "/api/blacklist", nil, 200, "", &catalog)
	if len(catalog.Rules) != 1 || catalog.Rules[0].ID != globalRule.ID {
		t.Fatalf("only the revoked rule should disappear after acknowledgement: %+v", catalog.Rules)
	}
	ack(b, baseB, capabilities)
	f.call("PUT", "/api/blacklist/"+globalRule.ID, map[string]any{"cidr": globalRule.CIDR, "nodeIds": []string{b.NodeID}}, 200, "", nil)
	f.call("POST", "/api/blacklist/publish", map[string]any{"ruleIds": []string{globalRule.ID}, "nodeIds": []string{b.NodeID}}, 200, "", &out)
	newB := out.Revisions[b.NodeID]
	if newB <= baseB || storedNode(f, a.NodeID).DesiredRevision != removed {
		t.Fatal("editing the global scope published to an unselected previous target")
	}
	state("revoke")
	f.call("POST", "/api/blacklist/publish", map[string]any{"ruleIds": []string{globalRule.ID}, "nodeIds": []string{a.NodeID}}, 200, "", &out)
	snap, err = revision(f.core.db, a.NodeID, out.Revisions[a.NodeID])
	if err != nil || len(snap.BlockedSources) != 0 || storedNode(f, b.NodeID).DesiredRevision != newB {
		t.Fatalf("publishing only to the previous target did not revoke its stale scope: %+v, %v", snap.BlockedSources, err)
	}
}
