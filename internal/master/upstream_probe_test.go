package master

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

func TestUpstreamProbeScopeAndCapability(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("primary"), f.joined("other")
	policy := &protocol.OriginTLS{ServerName: "origin.test"}
	group := protocol.Upstream{Name: "origins", Scope: "workers", NodeIDs: []string{a.NodeID}, Scheme: "https", OriginTLS: policy,
		Servers:     []protocol.UpstreamServer{{Address: "default.test:443"}},
		NodeServers: map[string][]protocol.UpstreamServer{a.NodeID: {{Address: "override.test:8443"}}}}
	f.call("POST", "/api/upstreams", group, 200, "", &group)
	site := protocol.Site{Name: "edge", Enabled: true, HTTPPort: 8080, NodeIDs: []string{a.NodeID}, Domains: []string{"edge.test"},
		Routes: []protocol.Route{{Path: "/group/", UpstreamID: group.ID}, {Path: "/direct/", Target: "https://direct.test", OriginTLS: policy, ProxyHost: "forward.test"}}}
	f.call("POST", "/api/services", site, 200, "", &site)
	if resp, err := http.Post(f.server.URL+"/api/upstreams/probe", "application/json", strings.NewReader("{}")); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("anonymous request got %d", resp.StatusCode)
		}
	}
	post := func(in upstreamProbeInput, code int) {
		t.Helper()
		f.call("POST", "/api/upstreams/probe", in, code, "", nil)
	}
	post(upstreamProbeInput{NodeID: a.NodeID, UpstreamID: group.ID}, 409)
	for _, n := range []protocol.JoinResponse{a, b} {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Capabilities: []string{protocol.UpstreamProbeCapability}, ConfirmOnline: true}, 200, n.Token, nil)
	}
	post(upstreamProbeInput{NodeID: b.NodeID, UpstreamID: group.ID}, 409)
	post(upstreamProbeInput{NodeID: b.NodeID, SiteID: site.ID}, 400)
	post(upstreamProbeInput{NodeID: a.NodeID, UpstreamID: group.ID, ServerIndex: 1}, 400)
	post(upstreamProbeInput{NodeID: a.NodeID, SiteID: site.ID, RouteIndex: -1}, 400)
	post(upstreamProbeInput{NodeID: a.NodeID, SiteID: site.ID, UpstreamID: group.ID}, 400)
	denied := f.call("POST", "/api/nodes/"+a.NodeID+"/publish", nil, 409, "", nil)
	if !strings.Contains(string(denied), protocol.OriginTLSCapability) {
		t.Fatalf("unverified legacy worker accepted: %s", denied)
	}
	for i, want := range []string{"https://override.test:8443/group/", "https://direct.test/direct/"} {
		got, err := resolveProbe(f.core.db, upstreamProbeInput{NodeID: a.NodeID, SiteID: site.ID, RouteIndex: i, Head: true})
		if err != nil || got.Target != want || got.OriginTLS == nil || *got.OriginTLS != *policy || got.Host != []string{"edge.test", "forward.test"}[i] {
			t.Fatalf("wrong backend: %+v %v", got, err)
		}
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, Capabilities: []string{protocol.OriginTLSCapability, protocol.RouteTuningCapability}, ConfirmOnline: true}, 200, a.Token, nil)
	snap, err := revision(f.core.db, a.NodeID, f.publish(a.NodeID))
	if err != nil || snap.Upstreams[0].OriginTLS.ServerName != policy.ServerName || snap.Sites[0].Routes[1].OriginTLS.ServerName != policy.ServerName {
		t.Fatalf("origin policies lost: %+v %v", snap, err)
	}
	snap.Upstreams = nil
	if err := checkCapabilities(Node{}, snap); err == nil || !strings.Contains(err.Error(), protocol.OriginTLSCapability) {
		t.Fatal("direct target missing capability check")
	}
}

func TestRealUpstreamProbeThroughWorker(t *testing.T) {
	bin := os.Getenv("NGP_TEST_NGINX")
	if bin == "" {
		t.Skip("set NGP_TEST_NGINX to run the Worker")
	}
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Host != "example.com" || r.TLS.ServerName != "example.com" {
			t.Errorf("unexpected probe %s %s %s", r.Method, r.Host, r.TLS.ServerName)
		}
		w.WriteHeader(204)
	}))
	defer backend.Close()
	f := newFixture(t)
	node, token := f.node("real")
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := worker.Join(ctx, worker.LocalOptions{Master: f.server.URL, Token: token, DataDir: dir, Nginx: bin, Version: "test"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- worker.Agent(ctx, dir, "test") }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if err := waitUntil(ctx, 5*time.Millisecond, func() (bool, error) {
		n, err := load[Node](f.core.db, "node", node)
		return slices.Contains(n.Capabilities, protocol.UpstreamProbeCapability), err
	}); err != nil {
		t.Fatal(err)
	}
	group := protocol.Upstream{Name: "test", Scheme: "https",
		Servers:     []protocol.UpstreamServer{{Address: "127.0.0.1:1"}},
		NodeServers: map[string][]protocol.UpstreamServer{node: {{Address: backend.Listener.Addr().String()}}},
		OriginTLS:   &protocol.OriginTLS{ServerName: "example.com", CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: backend.Certificate().Raw}))}}
	f.call("POST", "/api/upstreams", group, 200, "", &group)
	var out struct {
		Target string
		Steps  []protocol.ProbeStep
	}
	// Extra wire fields must not override the saved endpoint or inject headers.
	raw := f.call("POST", "/api/upstreams/probe", map[string]any{"nodeId": node, "upstreamId": group.ID, "head": true, "target": "http://not-allowed.test", "host": "other.test"}, 200, "", &out)
	if out.Target != backend.URL+"/" || len(out.Steps) != 4 || out.Steps[3].Failed || !strings.Contains(out.Steps[3].Detail, "204") || strings.Contains(string(raw), "BEGIN CERTIFICATE") {
		t.Fatalf("unexpected probe result: %s", raw)
	}
	if f.core.nextUpstreamProbe(node) != nil {
		t.Fatal("pending probe after response")
	}
}
