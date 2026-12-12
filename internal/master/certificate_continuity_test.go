package master

import (
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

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
