package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestServerNameRoutingPublishCapability(t *testing.T) {
	f := newFixture(t)
	joined := f.joined("worker")
	caps := []string{protocol.ManagedIngressCapability}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: joined.NodeID, Capabilities: caps, ConfirmOnline: true}, 200, joined.Token, nil)
	pattern := `~^\w+edge.alpha.test$`
	site := protocol.Site{
		Name: "imported", Enabled: true, HTTPPort: 8084, Domains: []string{"first.test"},
		ServerNamePatterns: []string{pattern}, NodeIDs: []string{joined.NodeID}, ManagedIngress: &protocol.ManagedIngress{HTTP: "return 200;"},
	}
	f.call("POST", "/api/services", site, 200, "", &site)
	f.call("POST", "/api/nodes/"+joined.NodeID+"/publish", nil, 409, "", nil)
	report := protocol.SyncRequest{NodeID: joined.NodeID, Capabilities: append(caps, protocol.ServerNameRoutingCapability), ConfirmOnline: true}
	f.call("POST", protocol.SyncPath, report, 200, joined.Token, nil)
	var preview struct{ Config string }
	f.call("GET", "/api/nodes/"+joined.NodeID+"/preview", nil, 200, "", &preview)
	if want := "server_name first.test " + pattern + ";"; !strings.Contains(preview.Config, want) {
		t.Fatalf("preview missing %q", want)
	}
	f.publish(joined.NodeID)
	site.ServerNamePatterns = nil
	site.DefaultHTTPS = true
	if err := checkCapabilities(Node{Capabilities: caps}, protocol.Snapshot{Sites: []protocol.Site{site}}); err == nil {
		t.Fatal("old worker accepted default HTTPS")
	}
}
