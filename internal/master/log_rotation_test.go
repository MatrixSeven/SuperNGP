package master

import (
	"reflect"
	"testing"

	"super-ngp/internal/protocol"
)

func TestPublishLogRotationUsesAppliedConfiguration(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	current := f.site(node.NodeID, "published", 8192)
	prior := f.publish(node.NodeID)
	url := "/api/log-policy/publish-rotation"
	in := map[string]any{"nodeId": node.NodeID, "expectedRevision": prior}
	f.call("POST", url, in, 409, "", nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, AppliedRevision: prior, ConfirmOnline: true}, 200, node.Token, nil)
	previous, err := revision(f.core.db, node.NodeID, prior)
	if err != nil {
		t.Fatal(err)
	}
	current.Name = "unpublished change"
	f.call("PUT", "/api/services/"+current.ID, current, 200, "", nil)
	f.call("PUT", "/api/log-policy", protocol.LogPolicy{Enabled: false, MaxMegabytes: 1024, KeepFiles: 5, ErrorLevel: "error", WorkerProcesses: "auto"}, 200, "", nil)
	var response struct{ Revision int64 }
	f.call("POST", url, in, 200, "", &response)
	actual, err := revision(f.core.db, node.NodeID, response.Revision)
	if err != nil {
		t.Fatal(err)
	}
	previous.Revision = response.Revision
	previous.LogPolicy.MaxMegabytes = 1024
	if response.Revision <= prior || !reflect.DeepEqual(actual, previous) {
		t.Fatal("rotation publish included changes outside the retained log size")
	}
}
