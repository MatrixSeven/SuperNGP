package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func statusAt(t *testing.T, f *fixture, site, node string) (serviceStatus, serviceDeployment) {
	t.Helper()
	var result serviceStatus
	f.call("GET", "/api/services/"+site+"/deployments", nil, 200, "", &result)
	for _, row := range result.Deployments {
		if row.NodeID == node {
			return result, row
		}
	}
	t.Fatalf("missing Worker %s in deployments", node)
	return result, serviceDeployment{}
}

func unpublish(f *fixture, site string) map[string]int64 {
	f.t.Helper()
	var out struct{ Revisions map[string]int64 }
	f.call("POST", "/api/services/"+site+"/unpublish", nil, 200, "", &out)
	return out.Revisions
}

func TestSiteRemovalPreservesFrozenNeighborsAndWaitsForReceipt(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	drop := f.site(node.NodeID, "drop", 8181)
	keep := f.site(node.NodeID, "keep", 8181)
	path := "/api/services/" + drop.ID

	s, r := statusAt(t, f, drop.ID, node.NodeID)
	if r.Status != "draft" || !s.CanDelete {
		t.Fatalf("unpublished draft %+v", r)
	}
	original := f.publish(node.NodeID)
	s, r = statusAt(t, f, drop.ID, node.NodeID)
	if s.CanDelete || r.Status != "queued" || r.DesiredSite.ID != drop.ID || r.AppliedPresent {
		t.Fatalf("queued deployment %+v", r)
	}
	ackActiveConfig(t, f, node, original, "")
	s, r = statusAt(t, f, drop.ID, node.NodeID)
	if s.CanDelete || r.Status != "applied" || r.AppliedSite.ID != drop.ID {
		t.Fatalf("applied deployment %+v", r)
	}
	f.call("DELETE", path, nil, 409, "", nil)
	keep.Name = "unpublished change"
	f.call("PUT", "/api/services/"+keep.ID, keep, 200, "", nil)
	drop.Enabled = false
	f.call("PUT", path, drop, 200, "", nil)
	s, r = statusAt(t, f, drop.ID, node.NodeID)
	if s.CanDelete || r.Status != "removal_pending" || !r.AppliedPresent || !r.DesiredPresent {
		t.Fatalf("disabled draft still runs on node: %+v", r)
	}
	next := unpublish(f, drop.ID)[node.NodeID]
	snap, e := revision(f.core.db, node.NodeID, next)
	if e != nil || len(snap.Sites) != 1 || snap.Sites[0].Name != "keep" {
		t.Fatalf("removing site published another draft: %#v %v", snap.Sites, e)
	}
	if len(unpublish(f, drop.ID)) != 0 {
		t.Fatal("retry while removal pending created another revision")
	}
	s, r = statusAt(t, f, drop.ID, node.NodeID)
	if s.CanDelete || r.Status != "removal_pending" || r.DesiredPresent || !r.AppliedPresent {
		t.Fatalf("removal waiting for receipt %+v", r)
	}
	f.call("DELETE", path, nil, 409, "", nil)
	// A failed removal stays protected. Retrying targets the same frozen configuration.
	m := protocol.Metrics{Time: time.Now().Add(-time.Minute)}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, AppliedRevision: original, AttemptedRevision: next, ApplyError: "reload failed", Metrics: &m}, 200, node.Token, nil)
	retry := unpublish(f, drop.ID)[node.NodeID]
	if retry <= next {
		t.Fatal("failed removal was not retried")
	}
	ackActiveConfig(t, f, node, retry, "")
	s, r = statusAt(t, f, drop.ID, node.NodeID)
	if !s.CanDelete || r.Status != "not-active" {
		t.Fatalf("confirmed removal %+v", r)
	}
	f.call("DELETE", path, nil, 200, "", nil)
	f.call("POST", "/api/nodes/"+node.NodeID+"/rollback", map[string]int64{"revision": original}, 409, "", nil)
}

func TestSiteRemovalBeforeFirstReceiptAndNeverEnrolled(t *testing.T) {
	f := newFixture(t)
	online := f.joined("running")
	pending, _ := f.node("pending")
	site := f.site(online.NodeID, "shared", 8182)
	site.NodeIDs = append(site.NodeIDs, pending)
	path := "/api/services/" + site.ID
	f.call("PUT", path, site, 200, "", nil)
	f.publish(online.NodeID)
	f.publish(pending)
	revs := unpublish(f, site.ID)
	s, r := statusAt(t, f, site.ID, online.NodeID)
	if s.CanDelete || !r.Unconfirmed || r.DesiredPresent || r.AppliedPresent {
		t.Fatalf("old deployment may be active before first receipt %+v", r)
	}
	_, r = statusAt(t, f, site.ID, pending)
	if r.Unconfirmed {
		t.Fatal("never-enrolled Worker could not have received old revision")
	}
	f.call("DELETE", path, nil, 409, "", nil)
	ackActiveConfig(t, f, online, revs[online.NodeID], "")
	f.call("DELETE", path, nil, 200, "", nil)
}

func TestFilterSiteResources(t *testing.T) {
	snap := protocol.Snapshot{
		Revision: 9, LogPolicy: protocol.LogPolicy{KeepFiles: 3},
		Challenges: []protocol.Challenge{{Domain: "verify.test"}},
		Sites: []protocol.Site{
			{ID: "one", HTTPSPort: 443, CertificateID: "cert", Routes: []protocol.Route{{UpstreamID: "both"}, {UpstreamID: "only-one"}}},
			{ID: "two", HTTPSPort: 443, CertificateID: "cert", Routes: []protocol.Route{{UpstreamID: "both"}}},
		},
		Certificates: []protocol.Certificate{{ID: "cert"}},
		Upstreams:    []protocol.Upstream{{ID: "both"}, {ID: "only-one"}},
	}
	left := filterSites(snap, func(s protocol.Site) bool { return s.ID == "two" })
	if len(left.Certificates) != 1 || len(left.Upstreams) != 1 || left.Upstreams[0].ID != "both" || len(left.Challenges) != 1 || left.LogPolicy.KeepFiles != 3 || len(snap.Upstreams) != 2 {
		t.Fatalf("incorrect frozen resources %#v", left)
	}
}

func TestRetirementAndCredentialRevocation(t *testing.T) {
	f := newFixture(t)
	n := f.joined("retire me")
	path := "/api/nodes/" + n.NodeID
	var rotate struct{ Token string }
	f.call("POST", path+"/rejoin", nil, 200, "", &rotate)
	var saved Node
	f.call("POST", path+"/retire", nil, 200, "", &saved)
	if saved.Status != "retired" || saved.RetiredAt == nil {
		t.Fatalf("missing audit %#v", saved)
	}
	var again Node
	f.call("POST", path+"/retire", nil, 200, "", &again)
	if !saved.RetiredAt.Equal(*again.RetiredAt) {
		t.Fatal("changed retirement timestamp")
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID}, 401, n.Token, nil)
	f.call("POST", protocol.JoinPath, joinInput(rotate.Token), 401, "", nil)
	f.call("POST", path+"/rejoin", nil, 409, "", nil)
	f.call("POST", path+"/publish", nil, 409, "", nil)
	f.call("PUT", path, map[string]string{"name": "rename", "address": "127.0.0.1"}, 409, "", nil)
	f.call("GET", path+"/logs", nil, 409, "", nil)
	var nodes []Node
	f.call("GET", "/api/nodes", nil, 200, "", &nodes)
	if len(nodes) != 1 || nodes[0].Status != "retired" {
		t.Fatalf("missing retained row %#v", nodes)
	}
	pending, token := f.node("untouched")
	f.call("POST", "/api/nodes/"+pending+"/retire", nil, 200, "", nil)
	f.call("POST", protocol.JoinPath, joinInput(token), 401, "", nil)
	saved.LastSeen = time.Now().Add(-24 * time.Hour)
	if e := put(f.core.db, "node", saved.ID, saved); e != nil {
		t.Fatal(e)
	}
	f.core.maintainNodes()
	var count int
	if e := f.core.db.QueryRow("SELECT count(*) FROM notices WHERE key=?", "offline:"+saved.ID).Scan(&count); e != nil || count != 0 {
		t.Fatalf("retirement raised offline alert: %d %v", count, e)
	}
	bad := protocol.Site{Name: "bad", Enabled: true, Domains: []string{"bad.test"}, HTTPPort: 81, NodeIDs: []string{saved.ID}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:9000"}}}
	f.call("POST", "/api/services", bad, 409, "", nil)
}

func TestRetirementReportsEveryLiveReference(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("source"), f.joined("other")
	site := f.site(a.NodeID, "edge", 8183)
	original := f.publish(a.NodeID)
	ackActiveConfig(t, f, a, original, "")
	c := certRecord{ID: "cert", Name: "ingress cert", Challenge: "http-01", HTTP01NodeIDs: []string{a.NodeID}, Domains: []string{"edge.test"}}
	m := migration{ID: "move", Status: "staged", SourceID: b.NodeID, TargetID: a.NodeID, SiteIDs: []string{site.ID}}
	u := protocol.Upstream{ID: "u", Name: "scoped", Scope: "workers", NodeIDs: []string{a.NodeID}}
	site.Routes = append(site.Routes, protocol.Route{Path: "/assets/", Type: "static", StaticPaths: map[string]string{a.NodeID: "/srv/assets"}})
	job := http01Job{CertificateJob: protocol.CertificateJob{ID: "acme"}, Ingress: map[string][]string{"edge.test": {a.NodeID}}}
	raw, _ := json.Marshal(job)
	e := transaction(f.core.db, func(tx *sql.Tx) error {
		for _, v := range []struct {
			kind, id string
			obj      any
		}{{"upstream", u.ID, u}, {"certificate", c.ID, c}, {"migration", m.ID, m}, {"site", site.ID, site}} {
			if e := put(tx, v.kind, v.id, v.obj); e != nil {
				return e
			}
		}
		_, e := tx.Exec("INSERT INTO http01_jobs(id,certificate,worker,deadline,status,body) VALUES(?,?,?,?,?,?)", job.ID, c.ID, b.NodeID, time.Now().Add(time.Hour).Unix(), "active", raw)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/nodes/" + a.NodeID
	var state retirement
	f.call("GET", path+"/retirement", nil, 200, "", &state)
	if state.CanRetire || state.Retired || state.NodeID != a.NodeID {
		t.Fatalf("unexpected preflight %#v", state)
	}
	text := strings.Join(state.Blockers, "\n")
	for _, need := range []string{"部署分配", "静态目录", "承载站点", "上游 scoped", "迁移 move", "证书 ingress cert", "签发任务 acme"} {
		if !strings.Contains(text, need) {
			t.Errorf("blockers %s missing %s", text, need)
		}
	}
	f.call("POST", path+"/retire", nil, 409, "", nil)
	f.call("POST", "/api/services/"+site.ID+"/unpublish", nil, 409, "", nil)
	f.call("PUT", "/api/certificates/"+c.ID+"/ingress", map[string]any{"http01NodeIds": []string{}}, 409, "", nil)
	if _, e := f.core.db.Exec("UPDATE http01_jobs SET status='succeeded' WHERE id=?", job.ID); e != nil {
		t.Fatal(e)
	}
	var view certRecord
	f.call("PUT", "/api/certificates/"+c.ID+"/ingress", map[string]any{"http01NodeIds": []string{b.NodeID}}, 200, "", &view)
	if !slices.Equal(view.HTTP01NodeIDs, []string{b.NodeID}) {
		t.Fatalf("wrong certificate ingress %v", view.HTTP01NodeIDs)
	}
	f.call("GET", path+"/retirement", nil, 200, "", &state)
	if strings.Contains(strings.Join(state.Blockers, ","), "ingress cert") {
		t.Fatal("removed certificate ingress still blocks retirement")
	}
}

func TestBacklogBeyondRetentionAcknowledgesAndPreservesReceipt(t *testing.T) {
	f := newFixture(t)
	n := f.joined("backlog")
	f.site(n.NodeID, "retention", 8282)
	rev := f.publish(n.NodeID)
	m := protocol.Metrics{Time: time.Now().AddDate(0, 0, -8), Requests: 80}
	in := protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: rev, AttemptedRevision: rev, Version: "backlog fixture", Metrics: &m}
	at := time.Now()
	f.call("POST", protocol.SyncPath, in, 200, n.Token, nil)
	if time.Since(at) > 3*time.Second {
		t.Fatal("expired sample incurred long-poll")
	}
	node, e := load[Node](f.core.db, "node", n.NodeID)
	if e != nil || node.AppliedRevision != rev || node.Version != in.Version || node.Metrics != nil {
		t.Fatalf("expired sample lost receipt or entered history: %v %v", node, e)
	}
	m.Time = time.Now().Add(-10 * time.Minute)
	for range 2 {
		at = time.Now()
		f.call("POST", protocol.SyncPath, in, 200, n.Token, nil)
		if time.Since(at) > 3*time.Second {
			t.Fatal("historical sample incurred long-poll")
		}
	}
	var count int
	if e := f.core.db.QueryRow("SELECT COUNT(*) FROM samples WHERE worker=?", n.NodeID).Scan(&count); e != nil || count != 1 {
		t.Fatalf("duplicate history %d %v", count, e)
	}
	m.Time = time.Now().Add(3 * time.Minute)
	in.Version = "worker clock ahead"
	at = time.Now()
	f.call("POST", protocol.SyncPath, in, 200, n.Token, nil)
	if time.Since(at) > 3*time.Second {
		t.Fatal("future sample incurred long-poll")
	}
	node, e = load[Node](f.core.db, "node", n.NodeID)
	if e != nil || node.Version != in.Version || node.Metrics.Time.Equal(m.Time) {
		t.Fatalf("clock skew disrupted heartbeat or entered history: %v %v", node, e)
	}
}

func TestConcurrentPublishAndDeleteLeaveManagedSiteConsistent(t *testing.T) {
	f := newFixture(t)
	n := f.joined("race")
	site := f.site(n.NodeID, "edge", 8184)
	start := make(chan struct{})
	type result struct {
		code int
		err  error
	}
	request := func(method, path string, done chan<- result) {
		<-start
		req, err := http.NewRequest(method, f.server.URL+path, nil)
		if err != nil {
			done <- result{err: err}
			return
		}
		resp, err := f.client.Do(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		_, err = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		done <- result{code: resp.StatusCode, err: err}
	}
	del, pub := make(chan result, 1), make(chan result, 1)
	go request("DELETE", "/api/services/"+site.ID, del)
	go request("POST", "/api/nodes/"+n.NodeID+"/publish", pub)
	close(start)
	d, p := <-del, <-pub
	if d.err != nil || p.err != nil || p.code != 200 || (d.code != 200 && d.code != 409) {
		t.Fatalf("publish %+v, delete %+v", p, d)
	}
	node, err := load[Node](f.core.db, "node", n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := revision(f.core.db, node.ID, node.DesiredRevision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = load[protocol.Site](f.core.db, "site", site.ID)
	if d.code == 200 && (len(snap.Sites) != 0 || !errors.Is(err, sql.ErrNoRows)) {
		t.Fatalf("orphaned deleted service %v %v", snap.Sites, err)
	}
	if d.code == 409 && (len(snap.Sites) != 1 || snap.Sites[0].ID != site.ID || err != nil) {
		t.Fatalf("lost service on concurrent publish %v %v", snap.Sites, err)
	}
}
