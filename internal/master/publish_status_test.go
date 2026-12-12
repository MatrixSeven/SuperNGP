package master

import (
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func publicationAck(f *fixture, node protocol.JoinResponse, rev int64, capabilities ...string) {
	f.t.Helper()
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, AppliedRevision: rev,
		AttemptedRevision: rev, ConfirmOnline: true, Capabilities: capabilities}, 200, node.Token, nil)
}

func TestPublicationChecksEverySiteSharingACertificate(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	chain, key := pair(t, "*.example.test")
	var cert certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &cert)
	var site protocol.Site
	for _, name := range []string{"first", "second"} {
		site = f.site(node.NodeID, name, 8080)
		site.Domains = []string{name + ".example.test"}
		site.HTTPSPort, site.CertificateID = 8443, cert.ID
		f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
	}
	snap, err := build(f.core.db, node.NodeID, nil)
	if err != nil || len(snap.Sites) != 2 || len(snap.Certificates) != 1 {
		t.Fatalf("expected two sites with one certificate: %v", err)
	}
	site.Domains = []string{"uncovered.test"}
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	var plans []publicationPlan
	f.call("GET", "/api/publish/status", nil, 200, "", &plans)
	if len(plans) != 1 || plans[0].Action != "blocked" ||
		!strings.Contains(plans[0].Reason, site.Name) || !strings.Contains(plans[0].Reason, site.Domains[0]) {
		t.Fatalf("missing site-specific certificate error: %+v", plans)
	}
}

func TestPublicationIgnoresServiceDisplayName(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	site := f.site(node.NodeID, "app", 8181)
	revision := f.publish(node.NodeID)
	ackActiveConfig(t, f, node, revision, "")

	site.Name = "App production"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
	var plans []publicationPlan
	f.call("GET", "/api/publish/status?nodeId="+node.NodeID, nil, 200, "", &plans)
	if len(plans) != 1 || plans[0].Action != "unchanged" {
		t.Fatalf("renaming a service should not create a publishable change: %+v", plans)
	}
	var status serviceStatus
	f.call("GET", "/api/services/"+site.ID+"/deployments", nil, 200, "", &status)
	if len(status.Deployments) != 1 || !status.Deployments[0].DraftMatchesApplied {
		t.Fatalf("renamed service should still show its configuration as applied: %+v", status.Deployments)
	}

	site.HTTPPort = 8182
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("GET", "/api/publish/status?nodeId="+node.NodeID, nil, 200, "", &plans)
	if plans[0].Action != "publish" || len(plans[0].Changes) != 1 {
		t.Fatalf("listener changes should remain publishable: %+v", plans)
	}
}

func TestPublicationSummaryReadsFreshProjectedDependencies(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("one"), f.joined("two")
	u := protocol.Upstream{Name: "shared", Algorithm: "round_robin", Servers: []protocol.UpstreamServer{{Address: "old.test:8080"}}}
	f.call("POST", "/api/upstreams", u, 200, "", &u)
	site := f.site(a.NodeID, "shared", 8080)
	site.NodeIDs = append(site.NodeIDs, b.NodeID)
	site.Routes[0].Target, site.Routes[0].UpstreamID = "", u.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	for _, node := range []protocol.JoinResponse{a, b} {
		publicationAck(f, node, f.publish(node.NodeID))
	}
	summary := func(syncing, offline, failed int) {
		t.Helper()
		var counts struct{ Syncing, Offline, Failed int }
		f.call("GET", "/api/publish/status?view=summary", nil, 200, "", &counts)
		if counts.Syncing != syncing || counts.Offline != offline || counts.Failed != failed {
			t.Fatalf("stale summary: %+v", counts)
		}
	}
	summary(0, 0, 0)
	u.Name = "display only"
	f.call("PUT", "/api/upstreams/"+u.ID, u, 200, "", nil)
	summary(0, 0, 0)
	u.Servers[0].Address = "new.test:8080"
	f.call("PUT", "/api/upstreams/"+u.ID, u, 200, "", nil)
	summary(2, 0, 0)
	n := storedNode(f, b.NodeID)
	n.LastSeen = time.Now().Add(-time.Hour)
	if err := put(f.core.db, "node", n.ID, n); err != nil {
		t.Fatal(err)
	}
	summary(2, 1, 0)
	var deployments serviceStatus
	f.call("GET", "/api/services/"+site.ID+"/deployments", nil, 200, "", &deployments)
	for _, d := range deployments.Deployments {
		if len(d.AppliedUpstreams) != 1 || d.AppliedUpstreams[0].Servers[0].Address != "old.test:8080" {
			t.Fatal("deployment used the draft upstream")
		}
	}
	if err := remove(f.core.db, "upstream", u.ID); err != nil {
		t.Fatal(err)
	}
	summary(0, 0, 2)
}
