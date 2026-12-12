package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestSharedAccessPolicyPublishing(t *testing.T) {
	f := newFixture(t)
	n := f.joined("edge-policy")
	site := f.site(n.NodeID, "policy-site", 8092)
	baseline := f.publish(n.NodeID)
	group := protocol.AccessPolicy{Name: "办公网", Mode: "allow_only"}
	f.call("POST", "/api/access-policies", group, 400, "", nil)
	group.Entries = []protocol.AccessEntry{{CIDR: "203.0.113.8; deny all;", Note: "invalid address"}}
	f.call("POST", "/api/access-policies", group, 400, "", nil)
	group.Entries = []protocol.AccessEntry{{CIDR: "203.0.113.8", Note: "公司出口"}}
	f.call("POST", "/api/access-policies", group, 200, "", &group)
	if group.Entries[0].CIDR != "203.0.113.8/32" {
		t.Fatalf("unexpected normalized policy: %+v", group)
	}
	site.Routes = append(site.Routes, protocol.Route{Path: "/admin/", Target: "http://127.0.0.1:8040", AccessPolicyID: group.ID})
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
	key := "/api/access-policies/" + group.ID
	response := f.call("DELETE", key, nil, 409, "", nil)
	if !strings.Contains(string(response), site.Name) {
		t.Fatalf("missing reference in response: %s", response)
	}
	rejected := f.call("POST", "/api/nodes/"+n.NodeID+"/publish", map[string]any{}, 409, "", nil)
	if !strings.Contains(string(rejected), protocol.AccessControlCapability) || storedNode(f, n.NodeID).DesiredRevision != baseline {
		t.Fatalf("unsupported Worker must keep its previous snapshot: %s", rejected)
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "v1.5.3", Capabilities: []string{protocol.AccessControlCapability}, ConfirmOnline: true}, 200, n.Token, nil)
	var preview struct{ Config string }
	f.call("GET", "/api/nodes/"+n.NodeID+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "allow 203.0.113.8/32;\n      deny all;") {
		t.Fatalf("expected path ACL in preview: %s", preview.Config)
	}
	first := f.publish(n.NodeID)
	group.Entries[0].CIDR = "2001:db8::/64"
	f.call("PUT", key, group, 200, "", nil)
	snap, err := revision(f.core.db, n.NodeID, first)
	if err != nil || len(snap.AccessPolicies) != 1 || snap.AccessPolicies[0].Entries[0].CIDR != "203.0.113.8/32" {
		t.Fatalf("editing a group must not change an already published snapshot: %+v, %v", snap.AccessPolicies, err)
	}
	next := f.publish(n.NodeID)
	snap, err = revision(f.core.db, n.NodeID, next)
	if err != nil || len(snap.AccessPolicies) != 1 || snap.AccessPolicies[0].Entries[0].CIDR != "2001:db8::/64" {
		t.Fatalf("new publication must carry the updated group: %+v, %v", snap.AccessPolicies, err)
	}
	site.Routes[1].AccessPolicyID = ""
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("DELETE", key, nil, 200, "", nil)
}
