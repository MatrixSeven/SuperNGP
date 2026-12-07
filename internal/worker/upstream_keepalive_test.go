package worker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestUpstreamKeepaliveRendering(t *testing.T) {
	u := protocol.Upstream{ID: "test", Algorithm: "least_conn", Servers: []protocol.UpstreamServer{{Address: "127.0.0.1:8080"}}}
	block, err := RenderUpstream(u)
	if err != nil || strings.Contains(block, "keepalive") {
		t.Fatalf("old block %q: %v", block, err)
	}
	raw, err := json.Marshal(u)
	if err != nil || strings.Contains(string(raw), "keepalive") {
		t.Fatal("changed legacy JSON")
	}
	u.Keepalive = 4096
	u.KeepaliveRequests = 100000
	u.KeepaliveTimeoutSeconds = 3600
	block, err = RenderUpstream(u)
	if err != nil || !strings.Contains(block, "fail_timeout=10s;\n    keepalive 4096;\n    keepalive_requests 100000;\n    keepalive_timeout 3600s;\n  }\n") {
		t.Fatalf("block %q: %v", block, err)
	}
	if whole, err := Render(protocol.Snapshot{Revision: 1, Upstreams: []protocol.Upstream{u}}, "/tmp/preview", 18321, "preview", true); err != nil || !strings.Contains(whole, block) {
		t.Fatalf("standalone block differs from publication: %v", err)
	}
	for _, params := range [][3]int{{-1, 0, 0}, {4097, 0, 0}, {1, -1, 0}, {1, 100001, 0}, {1, 0, -1}, {1, 0, 3601}, {0, 1, 0}, {0, 0, 1}} {
		u.Keepalive, u.KeepaliveRequests, u.KeepaliveTimeoutSeconds = params[0], params[1], params[2]
		if _, e := RenderUpstream(u); e == nil {
			t.Errorf("invalid Keepalive values accepted: %v", params)
		}
	}
	for _, v := range []struct {
		version string
		ok      bool
	}{{"nginx/1.15.2", false}, {"nginx/1.15.3", true}, {"nginx/1.24.0", true}, {"openresty/1.31.9.1", true}, {"unknown/1.31.9", false}} {
		if nginxVersionAtLeast(v.version, 1, 15, 3) != v.ok {
			t.Errorf("unexpected capability for %s", v.version)
		}
	}
}

func TestRealUpstreamKeepaliveReusesConnections(t *testing.T) {
	r, _ := testRuntime(t)
	if !slices.Contains(r.capabilities(), protocol.UpstreamKeepaliveCapability) {
		t.Skip("local nginx does not support upstream keepalive directives")
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.RemoteAddr) }))
	defer up.Close()
	port := testPort(t)
	u := protocol.Upstream{ID: "cache", Keepalive: 4, KeepaliveRequests: 2, KeepaliveTimeoutSeconds: 60, Servers: []protocol.UpstreamServer{{Address: strings.TrimPrefix(up.URL, "http://")}}}
	s := protocol.Site{ID: "edge", Enabled: true, HTTPPort: port, Domains: []string{"edge.test"}, Routes: []protocol.Route{{Path: "/", UpstreamID: u.ID, WebSocket: true}}}
	if e := r.Apply(protocol.Snapshot{Revision: 1, Upstreams: []protocol.Upstream{u}, Sites: []protocol.Site{s}}); e != nil {
		t.Fatal(e)
	}
	var peers []string
	for range 4 {
		code, peer, _ := getSite(t, port, "edge.test", "/")
		if code != 200 {
			t.Fatalf("nginx response %d: %s", code, peer)
		}
		peers = append(peers, peer)
	}
	if peers[0] != peers[1] || peers[1] == peers[2] || peers[2] != peers[3] {
		t.Fatalf("upstream connections for keepalive_requests=2: %v", peers)
	}
}
