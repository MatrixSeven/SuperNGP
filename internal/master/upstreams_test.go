package master

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestPreviewResolvedUpstreamAndGatePublication(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("A"), f.joined("B")
	u := protocol.Upstream{Name: "backends", Algorithm: "least_conn", Keepalive: 17, KeepaliveRequests: 200, KeepaliveTimeoutSeconds: 45, Servers: []protocol.UpstreamServer{{Address: "default.test:80"}}, NodeServers: map[string][]protocol.UpstreamServer{a.NodeID: {{Address: "override.test:81"}}}}
	preview := func(node string, want int) string {
		t.Helper()
		var out struct{ Config string }
		f.call("POST", "/api/upstreams/preview", map[string]any{"upstream": u, "nodeId": node}, want, "", &out)
		return out.Config
	}
	pc := preview("", 200)
	if !strings.Contains(pc, "upstream ngp_preview {") || !strings.Contains(pc, "server default.test:80") || strings.Contains(pc, "override.test") || !strings.Contains(pc, "keepalive_timeout 45s;") {
		t.Fatal(pc)
	}
	for _, test := range []struct{ node, addr string }{{a.NodeID, "override.test:81"}, {b.NodeID, "default.test:80"}} {
		if c := preview(test.node, 200); !strings.Contains(c, "server "+test.addr) {
			t.Fatal(c)
		}
	}
	u.Scope = "workers"
	u.NodeIDs = []string{a.NodeID}
	u.Servers = nil
	preview("", 400)
	preview(a.NodeID, 200)
	preview(b.NodeID, 409)
	u.Servers = []protocol.UpstreamServer{{Address: "default.test:80"}}
	u.ID = "bad id"
	preview(a.NodeID, 400)
	u.ID = ""
	u.Keepalive = 0
	preview(a.NodeID, 400)
	f.call("POST", "/api/upstreams", u, 400, "", nil)
	u.Keepalive = 17
	var before []protocol.Upstream
	f.call("GET", "/api/upstreams", nil, 200, "", &before)
	if len(before) != 0 {
		t.Fatal("preview wrote an upstream")
	}
	f.call("POST", "/api/upstreams", u, 200, "", &u)
	site := protocol.Site{Name: "edge", HTTPPort: 8080, Domains: []string{"edge.test"}, Enabled: true, NodeIDs: []string{a.NodeID}, Routes: []protocol.Route{{Path: "/", UpstreamID: u.ID}}}
	f.call("POST", "/api/services", site, 200, "", nil)
	reject := f.call("POST", "/api/nodes/"+a.NodeID+"/publish", nil, 409, "", nil)
	if !strings.Contains(string(reject), protocol.UpstreamKeepaliveCapability) {
		t.Fatalf("missing capability explanation: %s", reject)
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, Version: "next", Capabilities: []string{protocol.UpstreamKeepaliveCapability}, Metrics: &protocol.Metrics{Time: time.Now().Add(-time.Minute)}}, 200, a.Token, nil)
	rev := f.publish(a.NodeID)
	snap, e := revision(f.core.db, a.NodeID, rev)
	if e != nil || len(snap.Upstreams) != 1 || snap.Upstreams[0].KeepaliveRequests != 200 || snap.Upstreams[0].Servers[0].Address != "override.test:81" {
		t.Fatalf("wrong resolved upstream: %+v %v", snap, e)
	}
}

func TestBatchDeleteUpstreamsIsAuthenticatedAndAtomic(t *testing.T) {
	f := newFixture(t)
	node, _ := f.node("edge")
	var ids []string
	for _, name := range []string{"free1", "used", "free2"} {
		u := protocol.Upstream{Name: name, Servers: []protocol.UpstreamServer{{Address: "backend.test:80"}}}
		f.call("POST", "/api/upstreams", u, 200, "", &u)
		ids = append(ids, u.ID)
	}
	site := protocol.Site{Name: "used service", HTTPPort: 8080, Domains: []string{"edge.test"}, Enabled: true, NodeIDs: []string{node}, Routes: []protocol.Route{{Path: "/", UpstreamID: ids[1]}}}
	f.call("POST", "/api/services", site, 200, "", nil)
	for _, path := range []string{"/api/upstreams/batch-delete", "/api/upstreams/preview"} {
		resp, e := http.Post(f.server.URL+path, "application/json", strings.NewReader("{}"))
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatal("endpoint allowed anonymous request", path, resp.StatusCode)
		}
	}
	kill := func(selected []string, code int) int {
		t.Helper()
		var out struct{ Deleted int }
		f.call("POST", "/api/upstreams/batch-delete", map[string]any{"ids": selected}, code, "", &out)
		return out.Deleted
	}
	kill(ids, 409)
	kill([]string{ids[0], "missing"}, 404)
	kill(nil, 400)
	kill([]string{" "}, 400)
	kill([]string{ids[0], ids[0]}, 400)
	kill(make([]string, 101), 400)
	var remaining []protocol.Upstream
	f.call("GET", "/api/upstreams", nil, 200, "", &remaining)
	if len(remaining) != 3 {
		t.Fatal("part of a rejected batch was deleted")
	}
	if want := kill([]string{ids[0], ids[2]}, 200); want != 2 {
		t.Fatalf("bad deleted count %d", want)
	}
	f.call("GET", "/api/upstreams", nil, 200, "", &remaining)
	if len(remaining) != 1 || remaining[0].ID != ids[1] {
		t.Fatal("wrong remaining upstream")
	}
	f.call("DELETE", "/api/upstreams/"+ids[1], nil, 409, "", nil)
	f.call("DELETE", "/api/upstreams/"+ids[0], nil, 404, "", nil)
}
