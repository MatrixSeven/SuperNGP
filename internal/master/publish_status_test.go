package master

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestReviewedPublicationUsesExistingTargetUntilFailed(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	status := func(action string) publicationPlan {
		t.Helper()
		var plans []publicationPlan
		f.call("GET", "/api/publish/status?nodeId="+node.NodeID, nil, 200, "", &plans)
		if len(plans) != 1 || plans[0].Action != action || (plans[0].Token == "") != (action == "unchanged") {
			t.Fatalf("expected %s, got %+v", action, plans)
		}
		return plans[0]
	}
	publish := func(plan publicationPlan, code int) int64 {
		t.Helper()
		var result struct{ Revisions map[string]int64 }
		f.call("POST", "/api/publish", map[string]any{"nodeIds": []string{node.NodeID}, "review": map[string]string{node.NodeID: plan.Token}}, code, "", &result)
		return result.Revisions[node.NodeID]
	}
	status("unchanged")
	site := f.site(node.NodeID, "app", 8181)
	first := status("publish")
	if len(first.Changes) != 1 || first.Changes[0].SiteID != site.ID || first.Changes[0].Kind != "added" ||
		first.Changes[0].Fingerprint == "" || first.LargestService != site.Name || first.SyncBytes == 0 {
		t.Fatalf("new service change missing from plan: %+v", first)
	}
	n := storedNode(f, node.NodeID)
	if err := transaction(f.core.db, func(tx *sql.Tx) error {
		checked, _, err := preparePublication(tx, n)
		if err == nil && (checked.Token != first.Token || len(checked.Changes) != 0 || checked.LargestService != "") {
			t.Errorf("submit should verify the same token without rebuilding the preview: %+v", checked)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rev := publish(first, 200)
	if rev == 0 {
		t.Fatal("new draft did not create a target")
	}
	publish(first, 409)
	if synced := publish(status("sync"), 200); synced != rev {
		t.Fatalf("requesting sync created a revision: %d -> %d", rev, synced)
	}
	metric := protocol.Metrics{Time: time.Now().Add(-2 * time.Minute)}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{
		NodeID: node.NodeID, AttemptedRevision: rev, ApplyError: "reload failed", Metrics: &metric,
	}, 200, node.Token, nil)
	failed := status("retry")
	if failed.ApplyError != "reload failed" {
		t.Fatalf("worker error missing from plan: %+v", failed)
	}
	retried := publish(failed, 200)
	if retried <= rev {
		t.Fatalf("retry did not create a later revision: %d -> %d", rev, retried)
	}
	ackActiveConfig(t, f, node, retried, "")
	publish(status("unchanged"), 409)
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
	if len(plans) != 1 || plans[0].Action != "blocked" || plans[0].Token != "" ||
		!strings.Contains(plans[0].Reason, site.Name) || !strings.Contains(plans[0].Reason, site.Domains[0]) {
		t.Fatalf("missing site-specific certificate error: %+v", plans)
	}
}

func TestReviewedBatchIsAtomicWhenDraftChanges(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("first"), f.joined("second")
	f.site(a.NodeID, "a", 8181)
	site := f.site(b.NodeID, "b", 8181)
	var plans []publicationPlan
	f.call("GET", "/api/publish/status", nil, 200, "", &plans)
	review := map[string]string{}
	for _, plan := range plans {
		review[plan.NodeID] = plan.Token
	}
	site.Domains = append(site.Domains, "other.b.test")
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/publish", map[string]any{"nodeIds": []string{a.NodeID, b.NodeID}, "review": review}, 409, "", nil)
	var machine Node
	f.call("GET", "/api/nodes/"+a.NodeID, nil, 200, "", &machine)
	if machine.DesiredRevision != 0 {
		t.Fatalf("stale review committed an earlier machine in the batch: %+v", machine)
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
	if len(plans) != 1 || plans[0].Action != "unchanged" || plans[0].Token != "" {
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
	change := func(address string) string {
		u.Servers[0].Address = address
		f.call("PUT", "/api/upstreams/"+u.ID, u, 200, "", nil)
		var plans []publicationPlan
		f.call("GET", "/api/publish/status", nil, 200, "", &plans)
		if len(plans) != 2 || len(plans[0].Changes) != 1 || plans[0].Changes[0].Fingerprint == "" {
			t.Fatalf("bad plans: %+v", plans)
		}
		return plans[0].Changes[0].Fingerprint
	}
	if change("new.test:8080") == change("new.test:8081") {
		t.Fatal("same category upstream edits did not change the per-service fingerprint")
	}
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
