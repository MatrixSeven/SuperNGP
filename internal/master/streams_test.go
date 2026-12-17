package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestStreamDraftPublishAndRemoval(t *testing.T) {
	f := newFixture(t)
	node := f.joined("stream-worker")
	other := f.joined("http-only")
	raw := streamDraft{NodeID: node.NodeID, Stream: protocol.Stream{Name: "gateway", Protocol: "tcp", ListenIP: "127.0.0.1", Port: 18999}, Target: "router.test:7788", Enabled: true}
	f.call("POST", "/api/streams", raw, 409, "", nil)
	sync := func(caps ...string) {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, Capabilities: caps, ConfirmOnline: true}, 200, node.Token, nil)
	}
	sync(protocol.StreamTCP)
	var saved streamDraft
	f.call("POST", "/api/streams", raw, 200, "", &saved)
	f.call("POST", "/api/streams", raw, 400, "", nil)
	raw.Protocol = "udp"
	f.call("POST", "/api/streams", raw, 409, "", nil)
	raw.Enabled = false
	var disabled streamDraft
	f.call("POST", "/api/streams", raw, 200, "", &disabled)
	var plans []publicationPlan
	f.call("GET", "/api/publish/status?nodeId="+node.NodeID, nil, 200, "", &plans)
	if len(plans) != 1 || plans[0].Action != "publish" || plans[0].RuntimeChanged || len(plans[0].Changes) != 1 || plans[0].Changes[0].Kind != "added" {
		t.Fatalf("wrong initial publish plan %+v", plans)
	}
	var preview struct{ Config string }
	f.call("GET", "/api/nodes/"+node.NodeID+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "listen 127.0.0.1:18999; proxy_pass ngp_") || !strings.Contains(preview.Config, "router.test:7788") {
		t.Fatal(preview.Config)
	}
	if snap, err := build(f.core.db, other.NodeID, nil); err != nil || len(snap.Streams) != 0 {
		t.Fatal("stream leaked to other worker", snap, err)
	}
	first := f.publish(node.NodeID)
	sync(protocol.StreamTCP, protocol.StreamUDP)
	disabled.Enabled = true
	f.call("PUT", "/api/streams/"+disabled.ID, disabled, 200, "", nil)
	second := f.publish(node.NodeID)
	snap, err := revision(f.core.db, node.NodeID, second)
	if err != nil || len(snap.Streams) != 2 {
		t.Fatalf("missing stream in snapshot %+v err=%v", snap, err)
	}
	if err := checkCapabilities(Node{OS: "windows", Capabilities: []string{protocol.StreamTCP, protocol.StreamUDP}}, snap); err == nil {
		t.Fatal("Windows accepted UDP")
	}
	sync(protocol.StreamTCP)
	f.call("POST", "/api/nodes/"+node.NodeID+"/publish", nil, 409, "", nil)
	f.call("POST", "/api/nodes/"+node.NodeID+"/rollback", map[string]int64{"revision": first}, 200, "", nil)
	f.call("DELETE", "/api/streams/"+saved.ID, nil, 200, "", nil)
	f.call("DELETE", "/api/streams/"+disabled.ID, nil, 200, "", nil)
	f.call("POST", "/api/nodes/"+node.NodeID+"/rollback", map[string]int64{"revision": first}, 409, "", nil)
	last := f.publish(node.NodeID)
	if snap, err = revision(f.core.db, node.NodeID, last); err != nil || len(snap.Streams) != 0 {
		t.Fatal("stream listener survived removal", snap, err)
	}
}

func TestStreamResolvedUpstreamAndHTTPConflict(t *testing.T) {
	f := newFixture(t)
	node := f.joined("stream-worker")
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, Capabilities: []string{protocol.StreamTCP}, ConfirmOnline: true}, 200, node.Token, nil)
	f.site(node.NodeID, "web", 8080)
	up := protocol.Upstream{Name: "backends", Algorithm: "least_conn", Scheme: "https", Keepalive: 8, Servers: []protocol.UpstreamServer{{Address: "default.test:80"}}, NodeServers: map[string][]protocol.UpstreamServer{node.NodeID: {{Address: "override.test:9001", Weight: 2}}}}
	f.call("POST", "/api/upstreams", up, 200, "", &up)
	raw := streamDraft{NodeID: node.NodeID, Stream: protocol.Stream{Name: "gateway", Protocol: "tcp", ListenIP: "127.0.0.1", Port: 8080}, UpstreamID: up.ID, Enabled: true}
	f.call("POST", "/api/streams", raw, 409, "", nil)
	raw.Port = 8081
	f.call("POST", "/api/streams", raw, 200, "", &raw)
	conflict := protocol.Site{Name: "blocked", Domains: []string{"blocked.test"}, Enabled: true, HTTPPort: raw.Port, NodeIDs: []string{node.NodeID}}
	f.call("POST", "/api/services", conflict, 409, "", nil)
	conflict.Enabled = false
	f.call("POST", "/api/services", conflict, 200, "", nil)
	f.site(node.NodeID, "unrelated", 8091)
	f.site(f.joined("other-machine").NodeID, "same-port", raw.Port)
	up.Algorithm = "ip_hash"
	f.call("PUT", "/api/upstreams/"+up.ID, up, 409, "", nil)
	f.call("DELETE", "/api/upstreams/"+up.ID, nil, 409, "", nil)
	snap, err := revision(f.core.db, node.NodeID, f.publish(node.NodeID))
	if err != nil || len(snap.Streams) != 1 || len(snap.Upstreams) != 0 || snap.Streams[0].Servers[0].Address != "override.test:9001" || snap.Streams[0].Algorithm != "least_conn" {
		t.Fatal(snap, err)
	}
	if snap, err = buildSelected(f.core.db, node.NodeID, nil); err != nil || len(snap.Streams) != 0 {
		t.Fatal("partial publish pulled stream drafts", snap, err)
	}
}
