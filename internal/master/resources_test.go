package master

import (
	"context"

	"encoding/json"

	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func reportCaps(t *testing.T, f *fixture, n protocol.JoinResponse, features ...string) {
	t.Helper()
	// Supply work so the heartbeat returns immediately after reporting capabilities.
	f.publish(n.NodeID)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Version: "v1.1.0", Capabilities: features}, 200, n.Token, nil)
}
func TestUpstreamScopeAndNodeProjection(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.joined("A"), f.joined("B"), f.joined("C")
	reportCaps(t, f, a, "static", "sse")
	reportCaps(t, f, b, "static", "sse")
	defaults := []protocol.UpstreamServer{{Address: "backend.test:80"}}
	override := []protocol.UpstreamServer{{Address: "backend-b.test:81", Weight: 2}}
	u := protocol.Upstream{Name: "shared", Scope: "shared", Algorithm: "round_robin", Servers: defaults, NodeServers: map[string][]protocol.UpstreamServer{b.NodeID: override}}
	f.call("POST", "/api/upstreams", u, 200, "", &u)
	site := protocol.Site{Name: "both", Enabled: true, HTTPPort: 8171, Domains: []string{"two.test"}, NodeIDs: []string{a.NodeID, b.NodeID}, Routes: []protocol.Route{
		{Path: "/events", UpstreamID: u.ID, SSE: true},
		{Path: "/", Type: "static", StaticPaths: map[string]string{a.NodeID: "/srv/a", b.NodeID: "/srv/b", c.NodeID: "/srv/future"}, Index: "index.html", SPAFallback: true},
	}}
	f.call("POST", "/api/services", site, 200, "", &site)
	for _, tc := range []struct {
		node protocol.JoinResponse
		path string
		addr string
	}{{a, "/srv/a", "backend.test:80"}, {b, "/srv/b", "backend-b.test:81"}} {
		rev := f.publish(tc.node.NodeID)
		snap, e := revision(f.core.db, tc.node.NodeID, rev)
		if e != nil {
			t.Fatal(e)
		}
		checked := snap.Sites[0]
		if len(checked.NodeIDs) != 0 || checked.Routes[1].StaticPath != tc.path || len(checked.Routes[1].StaticPaths) > 0 || len(snap.Upstreams) != 1 {
			t.Fatal("scope or path leaked")
		}
		up := snap.Upstreams[0]
		if up.Scope != "" || len(up.NodeIDs) > 0 || len(up.NodeServers) > 0 || up.Servers[0].Address != tc.addr {
			t.Fatal("incorrect resolved backend")
		}
		encoded, _ := json.Marshal(snap)
		if strings.Contains(string(encoded), "/srv/future") {
			t.Fatal("other node mapped path leaked")
		}
	}
	u.Scope = "workers"
	u.NodeIDs = []string{a.NodeID}
	u.NodeServers = nil
	f.call("PUT", "/api/upstreams/"+u.ID, u, 409, "", nil)
	u.NodeIDs = []string{a.NodeID, b.NodeID}
	u.Servers = nil
	u.NodeServers = map[string][]protocol.UpstreamServer{a.NodeID: defaults, b.NodeID: override}
	f.call("PUT", "/api/upstreams/"+u.ID, u, 200, "", nil)
	missing := site
	missing.NodeIDs = []string{c.NodeID}
	f.call("PUT", "/api/services/"+site.ID, missing, 409, "", nil)
	delete(site.Routes[1].StaticPaths, b.NodeID)
	f.call("PUT", "/api/services/"+site.ID, site, 409, "", nil)
	site.Routes[1].StaticPaths[b.NodeID] = "relative/path"
	f.call("PUT", "/api/services/"+site.ID, site, 400, "", nil)
}
func TestCapabilityDowngradeCannotAcknowledgeOrFetchNewModes(t *testing.T) {
	f := newFixture(t)
	n := f.joined("mixed")
	reportCaps(t, f, n, "http2", "sse")
	chain, key := pair(t, "caps.test")
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	site := protocol.Site{Name: "caps", Enabled: true, NodeIDs: []string{n.NodeID}, Domains: []string{"caps.test"}, HTTPPort: 8190, HTTPSPort: 8443, CertificateID: cert.ID, HTTP2: true, Routes: []protocol.Route{{Path: "/", Target: "http://origin.test", SSE: true}}}
	f.call("POST", "/api/services", site, 200, "", &site)
	goal := f.publish(n.NodeID)
	report := protocol.SyncRequest{NodeID: n.NodeID, Version: "old", AppliedRevision: goal, AttemptedRevision: goal}
	// Cancellation bounds an idle long poll; the handler must finish committing the heartbeat first.
	ctx, cancel := context.WithCancel(context.Background())
	body, _ := json.Marshal(report)
	req := httptest.NewRequest("POST", protocol.SyncPath, strings.NewReader(string(body))).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+n.Token)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { f.core.ServeHTTP(w, req); close(done) }()
	waitCtx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	e := waitUntil(waitCtx, 5*time.Millisecond, func() (bool, error) {
		v, e := load[Node](f.core.db, "node", n.NodeID)
		return v.ApplyError != "" && v.AppliedRevision == 0, e
	})
	cancel()
	<-done
	if e != nil {
		t.Fatal(e)
	}
	var out protocol.SyncResponse
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil || out.Snapshot != nil {
		t.Fatal("old Worker received new config")
	}
	// Also try the case where a re-enrolled old Worker asks for a full snapshot.
	out, e = f.core.response(n.NodeID, protocol.SyncRequest{NodeID: n.NodeID})
	if e != nil || out.Snapshot != nil {
		t.Fatal("unsupported full snapshot released")
	}
	f.call("GET", "/api/nodes/"+n.NodeID+"/preview", nil, 409, "", nil)
	f.call("POST", "/api/nodes/"+n.NodeID+"/publish", nil, 409, "", nil)
	f.call("POST", "/api/nodes/"+n.NodeID+"/rollback", map[string]int64{"revision": goal}, 409, "", nil)
	report.AppliedRevision, report.AttemptedRevision = 0, 0
	report.Capabilities = []string{"http2", "sse"}
	f.call("POST", protocol.SyncPath, report, 200, n.Token, &out)
	if out.Snapshot == nil || out.Snapshot.Revision != goal {
		t.Fatal("updated Worker could not recover desired state")
	}
}
func TestMigrationRequiresDestinationBindings(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("source"), f.joined("destination")
	reportCaps(t, f, a, "static")
	reportCaps(t, f, b, "static")
	u := protocol.Upstream{Name: "app", Scope: "workers", NodeIDs: []string{a.NodeID}, NodeServers: map[string][]protocol.UpstreamServer{a.NodeID: {{Address: "127.0.0.1:7000"}}}}
	f.call("POST", "/api/upstreams", u, 200, "", &u)
	site := protocol.Site{Name: "moving", Enabled: true, NodeIDs: []string{a.NodeID}, Domains: []string{"moving.test"}, HTTPPort: 8333, Routes: []protocol.Route{{Path: "/backend", UpstreamID: u.ID}, {Path: "/", Type: "static", StaticPaths: map[string]string{a.NodeID: "/srv/old"}}}}
	f.call("POST", "/api/services", site, 200, "", &site)
	sourceRev := f.publish(a.NodeID)
	move := map[string]string{"sourceId": a.NodeID, "targetId": b.NodeID}
	f.call("POST", "/api/migrations", move, 409, "", nil)
	u.NodeIDs = append(u.NodeIDs, b.NodeID)
	u.NodeServers[b.NodeID] = []protocol.UpstreamServer{{Address: "127.0.0.1:8000"}}
	f.call("PUT", "/api/upstreams/"+u.ID, u, 200, "", nil)
	f.call("POST", "/api/migrations", move, 409, "", nil)
	site.Routes[1].StaticPaths[b.NodeID] = "/srv/new"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	var m migration
	f.call("POST", "/api/migrations", move, 200, "", &m)
	if m.SourceRevision != sourceRev {
		t.Fatal("adding destination-only mappings changed source revision")
	}
	target, e := revision(f.core.db, b.NodeID, m.TargetRevision)
	if e != nil || target.Sites[0].Routes[1].StaticPath != "/srv/new" || target.Upstreams[0].Servers[0].Address != "127.0.0.1:8000" {
		t.Fatal("migration reused source machine resources")
	}
	src, _ := load[protocol.Site](f.core.db, "site", site.ID)
	if !slices.Equal(src.NodeIDs, []string{a.NodeID}) {
		t.Fatal("stage moved live ownership")
	}

}
