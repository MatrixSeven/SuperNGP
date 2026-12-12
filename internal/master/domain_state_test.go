package master

import (
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

func TestSetDomainStateLeavesOtherDraftChangesUnpublished(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	reportCaps(t, f, node, protocol.DomainStateCapability)
	site := f.site(node.NodeID, "primary", 8193)
	sibling := "sibling.test"
	site.Domains = append(site.Domains, sibling)
	path := "/api/services/" + site.ID
	f.call("PUT", path, site, 200, "", &site)
	f.publish(node.NodeID)

	draft := site
	draft.Name = "new draft"
	f.call("PUT", path, draft, 200, "", &draft)
	var response struct{ Revisions map[string]int64 }
	f.call("PUT", path+"/domain-state", map[string]any{"domain": sibling, "enabled": false}, 200, "", &response)
	snap, err := revision(f.core.db, node.NodeID, response.Revisions[node.NodeID])
	if err != nil || len(snap.Sites) != 1 || snap.Sites[0].Name != site.Name ||
		!slices.Equal(snap.Sites[0].DisabledDomains, []string{sibling}) {
		t.Fatalf("published snapshot %v: %v", snap.Sites, err)
	}
	f.call("PUT", path, draft, 409, "", nil)
	var saved protocol.Site
	f.call("GET", path, nil, 200, "", &saved)
	if saved.Name != draft.Name || !slices.Equal(saved.DisabledDomains, []string{sibling}) {
		t.Fatalf("saved draft %+v", saved)
	}
	f.call("PUT", path+"/domain-state", map[string]any{"domain": sibling, "enabled": true}, 200, "", &response)
	snap, err = revision(f.core.db, node.NodeID, response.Revisions[node.NodeID])
	if err != nil || len(snap.Sites) != 1 || len(snap.Sites[0].DisabledDomains) != 0 {
		t.Fatalf("reopened snapshot %v: %v", snap.Sites, err)
	}
}
