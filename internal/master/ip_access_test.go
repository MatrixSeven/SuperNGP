package master

import (
	"testing"

	"super-ngp/internal/protocol"
)

func TestIPAccessUpdatesPublishedSiteWithoutPublishingDrafts(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("first"), f.joined("second")
	first := f.site(a.NodeID, "acl", 8080)
	first.NodeIDs = []string{a.NodeID, b.NodeID}
	f.call("PUT", "/api/services/"+first.ID, first, 200, "", &first)
	sibling := f.site(a.NodeID, "unchanged", 8081)
	firstRev, secondRev := f.publish(a.NodeID), f.publish(b.NodeID)
	first.Name, sibling.Name = "edit acl", "edit sibling"
	f.call("PUT", "/api/services/"+first.ID, first, 200, "", &first)
	f.call("PUT", "/api/services/"+sibling.ID, sibling, 200, "", nil)

	report := func(node protocol.JoinResponse, caps []string) {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{
			NodeID: node.NodeID, Capabilities: caps, ConfirmOnline: true,
		}, 200, node.Token, nil)
	}
	report(a, []string{protocol.IPAccessCapability})
	payload := map[string]any{"policy": protocol.IPAccess{Mode: "deny", Addresses: []string{"203.0.113.5"}}, "publish": true}
	endpoint := "/api/services/" + first.ID + "/ip-access"
	f.call("PUT", endpoint, payload, 409, "", nil)
	if n, _ := load[Node](f.core.db, "node", a.NodeID); n.DesiredRevision != firstRev {
		t.Fatal("partially updated the first Worker without capability on the second")
	}
	report(b, []string{protocol.IPAccessCapability})
	var published struct{ Revisions map[string]int64 }
	f.call("PUT", endpoint, payload, 200, "", &published)
	for node, before := range map[string]int64{a.NodeID: firstRev, b.NodeID: secondRev} {
		next := published.Revisions[node]
		if next <= before {
			t.Fatalf("node %s did not receive a new revision", node)
		}
		snap, err := revision(f.core.db, node, next)
		if err != nil {
			t.Fatal(err)
		}
		for _, site := range snap.Sites {
			if site.ID == first.ID && (site.IPAccess == nil || site.IPAccess.Addresses[0] != "203.0.113.5/32") {
				t.Fatalf("node %s did not receive the policy", node)
			}
			if site.Name == first.Name || site.Name == sibling.Name {
				t.Fatal("unrelated draft changes were published")
			}
		}
	}
	f.call("PUT", "/api/services/"+first.ID, first, 409, "", nil)
	f.call("GET", "/api/services/"+first.ID, nil, 200, "", &first)
	if first.IPAccess == nil {
		t.Fatal("editing a service with a stale ACL must not remove the ACL")
	}
}
