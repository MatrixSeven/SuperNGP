package master

import (
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestBlacklistPublishesWholeMachineDraftAndRevocations(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.example.test"
	a, b, c := f.joined("Worker A"), f.joined("Worker B"), f.joined("Worker C")
	var site protocol.Site
	f.call("POST", "/api/services", protocol.Site{Name: "入口", Enabled: true, HTTPPort: 8088,
		Domains: []string{"control.example.test", "one.example.test", "two.example.test"},
		NodeIDs: []string{a.NodeID, b.NodeID}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:8000"}}}, 200, "", &site)
	baseA, baseB := f.publish(a.NodeID), f.publish(b.NodeID)
	ack := func(n protocol.JoinResponse, applied, attempted int64, capabilities []string, applyError string) {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: applied, AttemptedRevision: attempted,
			ApplyError: applyError, Capabilities: capabilities, ConfirmOnline: true}, 200, n.Token, nil)
	}
	capabilities := []string{protocol.IPBlacklistCapability}
	ack(a, baseA, baseA, capabilities, "")
	ack(b, baseB, baseB, nil, "")
	ack(c, 0, 0, nil, "")

	site.Routes[0].Target = "http://127.0.0.1:8001"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "192.0.2.241", "siteId": site.ID, "domain": "control.example.test"}, 400, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "192.0.2.241", "publishNodeIds": []string{a.NodeID}}, 400, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidrs": []string{"192.0.2.241", "invalid"}}, 400, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidrs": []string{"192.0.2.241", "192.0.2.241/32"}}, 409, "", nil)

	var batch struct{ Rules []blacklistRule }
	f.call("POST", "/api/blacklist", map[string]any{"cidrs": []string{"192.0.2.241", "2001:db8:1::5"},
		"siteId": site.ID, "domain": "one.example.test", "note": "同一域名"}, 200, "", &batch)
	if len(batch.Rules) != 2 || batch.Rules[0].CIDR != "192.0.2.241/32" || batch.Rules[1].CIDR != "2001:db8:1::5/128" {
		t.Fatalf("batch should preserve two normalized drafts: %+v", batch.Rules)
	}
	var single struct{ Rule blacklistRule }
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "203.0.113.9", "nodeIds": []string{a.NodeID}}, 200, "", &single)
	global := single.Rule

	type result struct {
		Revisions map[string]int64
		Machines  map[string]blacklistMachine
	}
	publish := func(code int, ids ...string) result {
		t.Helper()
		var out result
		f.call("POST", "/api/blacklist/publish", map[string]any{"nodeIds": ids}, code, "", &out)
		return out
	}
	catalog := func() ([]blacklistRow, map[string]blacklistMachine) {
		t.Helper()
		var out struct {
			Rules    []blacklistRow
			Machines map[string]blacklistMachine
		}
		f.call("GET", "/api/blacklist", nil, 200, "", &out)
		return out.Rules, out.Machines
	}
	f.call("POST", "/api/blacklist/publish", map[string]any{"ruleIds": []string{global.ID}, "nodeIds": []string{a.NodeID}}, 400, "", nil)
	rows, machines := catalog()
	if len(rows) != 3 || machines[a.NodeID].State != "draft" || machines[a.NodeID].DraftCount != 3 || machines[b.NodeID].State != "blocked" || machines[c.NodeID].State != "unchanged" {
		t.Fatalf("drafts or readiness before publish: %+v, %+v", rows, machines)
	}
	publish(409, a.NodeID, b.NodeID)
	if storedNode(f, a.NodeID).DesiredRevision != baseA || storedNode(f, b.NodeID).DesiredRevision != baseB {
		t.Fatal("unsupported Worker must roll back every selected machine")
	}

	out := publish(200, a.NodeID, a.NodeID, c.NodeID)
	firstA := out.Revisions[a.NodeID]
	if len(out.Revisions) != 1 || firstA <= baseA || out.Machines[a.NodeID].State != "queued" || out.Machines[c.NodeID].State != "unchanged" {
		t.Fatalf("only one whole blacklist revision should be queued: %+v", out)
	}
	snap, err := revision(f.core.db, a.NodeID, firstA)
	if err != nil || len(snap.BlockedSources) != 3 || snap.Sites[0].Routes[0].Target != "http://127.0.0.1:8000" ||
		!slices.Equal(snap.BlacklistExemptHosts, []string{"control.example.test"}) {
		t.Fatalf("whole-worker publish lost rules, control exemption or draft isolation: %+v, %v", snap, err)
	}
	out = publish(200, a.NodeID)
	if len(out.Revisions) != 0 || out.Machines[a.NodeID].State != "queued" || out.Machines[a.NodeID].DesiredRevision != firstA {
		t.Fatalf("pending publication created a duplicate or lost its receipt: %+v", out)
	}
	ack(a, firstA, firstA, capabilities, "")

	f.call("DELETE", "/api/blacklist/"+batch.Rules[0].ID, nil, 200, "", nil)
	f.call("PUT", "/api/blacklist/"+global.ID, map[string]any{"cidr": global.CIDR, "nodeIds": []string{b.NodeID}}, 200, "", nil)
	if storedNode(f, a.NodeID).DesiredRevision != firstA {
		t.Fatal("individual draft deletes and edits cannot publish")
	}
	rows, machines = catalog()
	if machines[a.NodeID].State != "draft" || machines[a.NodeID].DraftCount != 1 || machines[a.NodeID].AppliedCount != 3 || len(rows) != 3 || !rows[2].Deleted {
		t.Fatalf("deletion and scope moves should appear before publish: %+v %+v", rows, machines)
	}
	ack(b, baseB, baseB, capabilities, "")
	firstB := publish(200, b.NodeID).Revisions[b.NodeID]
	if firstB <= baseB || storedNode(f, a.NodeID).DesiredRevision != firstA {
		t.Fatal("publication touched an unselected Worker")
	}
	ack(b, baseB, firstB, capabilities, "nginx -t failed")
	_, machines = catalog()
	if machines[b.NodeID].State != "failed" || machines[b.NodeID].Error != "nginx -t failed" {
		t.Fatalf("failed receipt not exposed: %+v", machines[b.NodeID])
	}
	out = publish(200, b.NodeID)
	secondB := out.Revisions[b.NodeID]
	bSnap, err := revision(f.core.db, b.NodeID, secondB)
	if err != nil || secondB <= firstB || len(bSnap.BlockedSources) != 2 {
		t.Fatalf("retry did not queue the whole Worker B blacklist: %+v, %v", bSnap.BlockedSources, err)
	}
	out = publish(200, a.NodeID)
	secondA := out.Revisions[a.NodeID]
	snap, err = revision(f.core.db, a.NodeID, secondA)
	if err != nil || !slices.Equal(snap.BlockedSources, []protocol.BlockedSource{batch.Rules[1].BlockedSource}) {
		t.Fatalf("whole publish failed to remove both old entries from Worker A: %+v, %v", snap.BlockedSources, err)
	}
	ack(a, secondA, secondA, capabilities, "")
	rows, machines = catalog()
	if len(rows) != 2 || machines[a.NodeID].State != "applied" || machines[a.NodeID].AppliedCount != 1 {
		t.Fatalf("revocation receipt was not recorded: %+v %+v", rows, machines)
	}
	f.call("DELETE", "/api/blacklist/"+batch.Rules[1].ID, nil, 200, "", nil)
	lastA := publish(200, a.NodeID).Revisions[a.NodeID]
	snap, err = revision(f.core.db, a.NodeID, lastA)
	if err != nil || len(snap.BlockedSources) != 0 || len(snap.BlacklistExemptHosts) != 0 {
		t.Fatalf("last removal should install an empty blacklist: %+v, %v", snap, err)
	}

	// The normal service workflow preserves the previously published blacklist.
	fullB := f.publish(b.NodeID)
	bSnap, err = revision(f.core.db, b.NodeID, fullB)
	if err != nil || len(bSnap.BlockedSources) != 2 {
		t.Fatalf("service publish pulled pending blacklist drafts into Worker B: %+v, %v", bSnap.BlockedSources, err)
	}
	var preview struct{ Config string }
	f.call("GET", "/api/nodes/"+b.NodeID+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "control.example.test 0;") {
		t.Fatal("service configuration preview lost control domain exemption")
	}
}

func TestBlacklistSavePublishesOfflineAndExpiryRevokesOnlyPublishedRules(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.example.test"
	a, b := f.joined("online"), f.joined("offline")
	for _, n := range []protocol.JoinResponse{a, b} {
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID,
			Capabilities: []string{protocol.IPBlacklistCapability}, ConfirmOnline: true}, 200, n.Token, nil)
	}
	offline := storedNode(f, b.NodeID)
	offline.LastSeen = time.Now().Add(-time.Hour)
	if err := put(f.core.db, "node", offline.ID, offline); err != nil {
		t.Fatal(err)
	}
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "203.0.113.1"}, 200, "", nil)
	var saved struct {
		Rule      blacklistRule
		Revisions map[string]int64
		Machines  map[string]blacklistMachine
	}
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "203.0.113.2", "lifetimeHours": 1, "publish": true}, 200, "", &saved)
	if len(saved.Revisions) != 2 || saved.Rule.ExpiresAt == nil {
		t.Fatalf("temporary rule and all enrolled machines expected: %+v", saved)
	}
	for _, n := range []protocol.JoinResponse{a, b} {
		m := saved.Machines[n.NodeID]
		snap, err := revision(f.core.db, n.NodeID, saved.Revisions[n.NodeID])
		if err != nil || len(snap.BlockedSources) != 2 || m.Added != 2 || m.Removed != 0 || m.State != "queued" {
			t.Fatalf("immediate publish did not queue one whole list for %s: %+v, %+v, %v", n.NodeID, m, snap.BlockedSources, err)
		}
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: snap.Revision,
			AttemptedRevision: snap.Revision, Capabilities: []string{protocol.IPBlacklistCapability}, ConfirmOnline: true}, 200, n.Token, nil)
	}
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "203.0.113.3"}, 200, "", nil)
	if err := f.core.expireBlacklist(saved.Rule.ExpiresAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []protocol.JoinResponse{a, b} {
		m := storedNode(f, n.NodeID)
		snap, err := revision(f.core.db, n.NodeID, m.DesiredRevision)
		if err != nil || m.DesiredRevision <= saved.Revisions[n.NodeID] ||
			len(snap.BlockedSources) != 1 || snap.BlockedSources[0].CIDR != "203.0.113.1/32" {
			t.Fatalf("expiry did not revoke only the expired rule: %+v, %v", snap.BlockedSources, err)
		}
	}
	var listResult struct{ Rules []blacklistRow }
	f.call("GET", "/api/blacklist", nil, 200, "", &listResult)
	i := slices.IndexFunc(listResult.Rules, func(row blacklistRow) bool { return row.ID == saved.Rule.ID })
	if i < 0 || !listResult.Rules[i].Expired || listResult.Rules[i].Nodes[b.NodeID].State != "removing" {
		t.Fatalf("expired rule disappeared before machines acknowledged revocation: %+v", listResult.Rules)
	}
	var audit struct{ Rows []blacklistAudit }
	f.call("GET", "/api/blacklist/audit", nil, 200, "", &audit)
	if len(audit.Rows) == 0 || audit.Rows[0].Action != "expired" || audit.Rows[0].Actor != "系统" {
		t.Fatalf("automatic expiry is missing from audit: %+v", audit)
	}
}

func TestBlacklistImportPreviewAndRestoreRetainRuleData(t *testing.T) {
	f := newFixture(t)
	input := map[string]any{"cidrs": []string{"203.0.113.9", "203.0.113.9/32", "invalid"}, "source": "import", "note": "复核"}
	var rows []blacklistImportLine
	f.call("POST", "/api/blacklist/import/preview", input, 200, "", &rows)
	if len(rows) != 3 || rows[0].State != "valid" || rows[1].State != "duplicate" || rows[2].State != "invalid" {
		t.Fatalf("import preview must classify every input: %+v", rows)
	}
	var result struct {
		Rules   []blacklistRule
		Skipped []blacklistImportLine
	}
	f.call("POST", "/api/blacklist", input, 200, "", &result)
	if len(result.Rules) != 1 || len(result.Skipped) != 2 {
		t.Fatalf("import should save valid unique rows and report skips: %+v", result)
	}
	rule := result.Rules[0]
	f.call("POST", "/api/blacklist/batch-delete", map[string]any{"ids": []string{rule.ID}}, 200, "", nil)
	f.call("POST", "/api/blacklist/batch-restore", map[string]any{"ids": []string{rule.ID}}, 200, "", nil)
	restored, err := load[blacklistRule](f.core.db, blacklistKind, rule.ID)
	if err != nil || restored.CIDR != rule.CIDR || restored.Note != rule.Note {
		t.Fatalf("restore did not retain rule content: %+v, %v", restored, err)
	}
}
