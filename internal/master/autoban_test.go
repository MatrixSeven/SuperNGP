package master

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestAutoBanObserveBatchReleaseAndExpiry(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.test"
	a, b := f.joined("a"), f.joined("b")
	var site protocol.Site
	f.call("POST", "/api/services", protocol.Site{Name: "app", Domains: []string{"app.test", "control.test"}, Enabled: true, HTTPPort: 8088,
		NodeIDs: []string{a.NodeID, b.NodeID}, Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:8000"}}}, 200, "", &site)
	baseA, baseB := f.publish(a.NodeID), f.publish(b.NodeID)
	sync := func(node protocol.JoinResponse, rev int64, m *protocol.Metrics) *protocol.AutoBanPolicy {
		t.Helper()
		caps := []string{protocol.IPBlacklistCapability}
		if node.NodeID == a.NodeID {
			caps = append(caps, protocol.AutoBanCapability)
		}
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, AppliedRevision: rev, AttemptedRevision: rev,
			Capabilities: caps, ConfirmOnline: true, Metrics: m}, 200, node.Token, &out)
		return out.AutoBan
	}
	if sync(a, baseA, nil) != nil {
		t.Fatal("must start disabled")
	}
	input := protocol.AutoBanPolicy{Mode: "observe", Exempt: []string{"192.0.2.1/24"}, Rules: []protocol.AutoBanRule{
		{SiteID: site.ID, Domain: "app.test", Source: "direct", Path: "/login", Codes: []int{401, 403}, Threshold: 4, Window: 60, Minutes: 5},
	}}
	const path = "/api/blacklist/auto"
	f.call("PUT", path, input, 200, "", nil)
	p := sync(a, baseA, nil)
	if p == nil || p.Mode != "observe" || !slices.Equal(p.Exempt, []string{"192.0.2.0/24"}) || sync(b, baseB, nil) != nil {
		t.Fatalf("unexpected policy %+v", p)
	}
	var currentTag string
	for range 2 {
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, AppliedRevision: baseA, AttemptedRevision: baseA,
			Capabilities: []string{protocol.IPBlacklistCapability, protocol.AutoBanCapability}, ConfirmOnline: true, AutoBanTag: currentTag}, 200, a.Token, &out)
		if out.AutoBanTag == "" || (out.AutoBan != nil) != (currentTag == "") || currentTag != "" && out.AutoBanTag != currentTag {
			t.Fatal("unchanged heartbeat should only return policy tag")
		}
		currentTag = out.AutoBanTag
	}
	timestamp := time.Now()
	report := func(ip ...string) *protocol.Metrics {
		timestamp = timestamp.Add(time.Millisecond)
		m := &protocol.Metrics{Time: timestamp}
		for _, v := range ip {
			m.AutoBanHits = append(m.AutoBanHits, protocol.AutoBanHit{RuleID: p.Rules[0].ID, Client: v, Started: p.Since, At: p.Since, Revision: baseA})
		}
		return m
	}
	const client = "198.51.100.7"
	sample := report(client, "192.0.2.5", "127.0.0.1", "invalid")
	sync(a, baseA, sample)
	sync(a, baseA, sample)
	if err := f.core.expireBlacklist(time.Now()); err != nil {
		t.Fatal(err)
	}
	var history struct{ Events []autoBanEvent }
	f.call("GET", path, nil, 200, "", &history)
	if len(history.Events) != 1 || history.Events[0].State != "observed" || storedNode(f, a.NodeID).DesiredRevision != baseA {
		t.Fatalf("observation, exemptions or deduplication failed: %+v", history)
	}
	old := report(client)
	input.Mode = "block"
	f.call("PUT", path, input, 200, "", nil)
	p = sync(a, baseA, old)
	if p == nil || p.Mode != "block" {
		t.Fatal("execution policy missing")
	}
	f.call("GET", path, nil, 200, "", &history)
	if len(history.Events) > 0 {
		t.Fatal("older observation was accepted for blocking")
	}
	// Neither a service draft nor a pending manual blacklist entry can leak.
	site.Routes[0].Target = "http://127.0.0.1:8001"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/blacklist", map[string]any{"cidr": "203.0.113.10"}, 200, "", nil)
	sync(a, baseA, report(client, client, "2001:db8::4", "192.0.2.29"))
	if storedNode(f, a.NodeID).DesiredRevision != baseA || storedNode(f, b.NodeID).DesiredRevision != baseB {
		t.Fatal("heartbeat triggered premature reload")
	}
	if err := put(f.core.db, "migration", "move", migration{ID: "move", Status: "staged", TargetID: b.NodeID}); err != nil {
		t.Fatal(err)
	}
	if err := f.core.expireBlacklist(time.Now()); err != nil {
		t.Fatal(err)
	}
	check := func(node string, want int) protocol.Snapshot {
		t.Helper()
		snap, err := revision(f.core.db, node, storedNode(f, node).DesiredRevision)
		if err != nil || len(snap.BlockedSources) != want || snap.Sites[0].Routes[0].Target != "http://127.0.0.1:8000" {
			t.Fatalf("unexpected snapshot %+v %v", snap, err)
		}
		for _, v := range snap.BlockedSources {
			if v.SiteID != site.ID || v.Domain != "app.test" || !slices.Contains([]string{client + "/32", "2001:db8::4/128"}, v.CIDR) {
				t.Fatalf("invalid automatic scope %+v", v)
			}
		}
		return snap
	}
	one := check(a.NodeID, 2)
	check(b.NodeID, 0)
	if err := remove(f.core.db, "migration", "move"); err != nil {
		t.Fatal(err)
	}
	held := storedNode(f, b.NodeID)
	held.Recovery = &nodeRecovery{State: "observed"}
	if err := put(f.core.db, "node", held.ID, held); err != nil {
		t.Fatal(err)
	}
	if err := f.core.expireBlacklist(time.Now()); err != nil {
		t.Fatal(err)
	}
	check(b.NodeID, 0)
	held.Recovery = nil
	if err := put(f.core.db, "node", held.ID, held); err != nil {
		t.Fatal(err)
	}
	if err := f.core.expireBlacklist(time.Now()); err != nil {
		t.Fatal(err)
	}
	two := check(b.NodeID, 2)
	sync(b, two.Revision, nil)
	if !slices.Equal(one.BlockedSources, two.BlockedSources) || !slices.Equal(one.BlacklistExemptHosts, []string{"control.test"}) {
		t.Fatal("unequal domain protection")
	}
	id := one.BlockedSources[0].ID
	rule, err := load[blacklistRule](f.core.db, blacklistKind, id)
	if err != nil || !rule.Automatic || len(rule.PendingNodes) > 0 || !strings.Contains(rule.Note, "/login") || rule.ExpiresAt == nil {
		t.Fatalf("missing reason or expiry %+v", rule)
	}
	if err := f.core.expireBlacklist(time.Now()); err != nil {
		t.Fatal(err)
	}
	if storedNode(f, a.NodeID).DesiredRevision != one.Revision {
		t.Fatal("duplicate revision")
	}
	f.call("POST", path+"/"+id+"/release", nil, 200, "", nil)
	f.call("POST", path+"/"+id+"/release", nil, 409, "", nil)
	for _, node := range []string{a.NodeID, b.NodeID} {
		if snap := check(node, 1); snap.BlockedSources[0].ID == id {
			t.Fatal("wrong release")
		}
	}
	if err := f.core.expireBlacklist(rule.ExpiresAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	check(a.NodeID, 0)
	last := check(b.NodeID, 0)
	countRemoved := func(minutes int, want int) {
		t.Helper()
		if err := f.core.expireBlacklist(time.Now().Add(time.Duration(minutes) * time.Minute)); err != nil {
			t.Fatal(err)
		}
		removed, err := list[blacklistRule](f.core.db, blacklistRemovedKind)
		if err != nil || len(removed) != want {
			t.Fatalf("after %d minutes: %+v %v", minutes, removed, err)
		}
	}
	countRemoved(90, 2) // B has not acknowledged either revocation.
	sync(b, last.Revision, nil)
	countRemoved(90, 0)
	var audit struct{ Rows []blacklistAudit }
	f.call("GET", "/api/blacklist/audit", nil, 200, "", &audit)
	if len(audit.Rows) < 3 || audit.Rows[0].Action != "expired" || audit.Rows[1].Action != "released" || audit.Rows[2].Action != "auto" {
		t.Fatalf("missing audit %+v", audit)
	}
}

func TestAutoBanRejectsUnsafeRules(t *testing.T) {
	f := newFixture(t)
	node := f.joined("n")
	site := f.site(node.NodeID, "app", 8099)
	f.core.opts.PublicURL = "https://app.test"
	r := protocol.AutoBanRule{SiteID: site.ID, Domain: "app.test", Source: "direct", Path: "/login", Codes: []int{401}, Threshold: 10, Window: 60, Minutes: 15}
	check := func(status int) {
		t.Helper()
		f.call("PUT", "/api/blacklist/auto", protocol.AutoBanPolicy{Mode: "block", Rules: []protocol.AutoBanRule{r}}, status, "", nil)
	}
	check(400)
	f.core.opts.PublicURL = "https://admin.test"
	check(200)
	r.Source = "proxy"
	check(400)
	r.Source = "direct"
	r.Path = "/"
	check(400)
	r.Path = "/.well-known/acme-challenge/token"
	check(400)
	r.Path = "/login"
	r.Codes = []int{503}
	check(400)
	r.Codes = []int{401}
	r.Threshold = 1
	check(400)
	if err := remove(f.core.db, "site", site.ID); err != nil {
		t.Fatal(err)
	}
	var off protocol.AutoBanPolicy
	f.call("PUT", "/api/blacklist/auto", protocol.AutoBanPolicy{Mode: "off"}, 200, "", &off)
	if off.Mode != "off" || len(off.Rules) != 1 || off.Rules[0].Threshold != 10 {
		t.Fatalf("disable changed saved configuration: %+v", off)
	}
}

func TestAutoBanReleaseWindowAndBatchLimit(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	cfg := autoBanConfig{AutoBanPolicy: protocol.AutoBanPolicy{Mode: "block", Rules: []protocol.AutoBanRule{
		{ID: "test", SiteID: "app", Domain: "app.test", Path: "/login", Source: "direct", Window: 3600, Minutes: 1, Threshold: 10, Codes: []int{401}},
	}}}
	released := blacklistRule{BlockedSource: protocol.BlockedSource{ID: "released", SiteID: "app", Domain: "app.test", CIDR: "192.0.2.1/32"}, Automatic: true, Expired: true, UpdatedAt: now.Add(-59 * time.Minute).Format(time.RFC3339Nano)}
	if err := put(f.core.db, blacklistRemovedKind, released.ID, released); err != nil {
		t.Fatal(err)
	}
	if err := put(f.core.db, "system", "auto-ban", cfg); err != nil {
		t.Fatal(err)
	}
	var events []autoBanEvent
	for i := 1; i <= 34; i++ {
		ip := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
		hit := protocol.AutoBanHit{Client: ip.String(), RuleID: "test", Started: now.Unix() - 3599, At: now.Unix()}
		events = append(events, autoBanEvent{AutoBanHit: hit, State: "pending"})
	}
	if err := put(f.core.db, "system", "auto-ban-events", events); err != nil {
		t.Fatal(err)
	}
	if err := f.core.expireBlacklist(now); err != nil {
		t.Fatal(err)
	}
	rows, err := list[blacklistRule](f.core.db, blacklistKind)
	if err != nil || len(rows) != 32 || slices.ContainsFunc(rows, func(rule blacklistRule) bool { return rule.CIDR == released.CIDR }) {
		t.Fatalf("recently released IP re-blocked or batch limit exceeded: %+v %v", rows, err)
	}
	events, err = autoBanEvents(f.core.db)
	if err != nil || events[0].State != "skipped" || events[33].State != "limited" {
		t.Fatalf("unexpected event results: %+v %v", events, err)
	}
}

func TestAutoBanMachineScopes(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.test"
	a, b := f.joined("a"), f.joined("b")
	site := f.site(a.NodeID, "one", 8080)
	f.site(b.NodeID, "two", 8080)
	revA, revB := f.publish(a.NodeID), f.publish(b.NodeID)
	const path = "/api/blacklist/auto"
	rule := protocol.AutoBanRule{Scope: "nodes", Path: "/", Codes: []int{401}, Threshold: 3, Window: 60, Minutes: 5}
	save := func(code int) {
		t.Helper()
		f.call("PUT", path, protocol.AutoBanPolicy{Mode: "block", Rules: []protocol.AutoBanRule{rule}}, code, "", nil)
	}
	save(400) // Empty machine selection must not turn into global scope.
	rule.NodeIDs = []string{a.NodeID}
	rule.Scope = "global"
	save(400)
	rule.Scope, rule.Domain = "nodes", "one.test"
	save(400)
	rule.Domain = ""
	save(200)
	caps := []string{protocol.AutoBanCapability, protocol.IPBlacklistCapability}
	sync := func(node protocol.JoinResponse, rev int64, hit *protocol.AutoBanHit) *protocol.AutoBanPolicy {
		t.Helper()
		in := protocol.SyncRequest{NodeID: node.NodeID, Capabilities: caps, AppliedRevision: rev, AttemptedRevision: rev, ConfirmOnline: true}
		if hit != nil {
			hit.Revision = rev
			in.Metrics = &protocol.Metrics{Time: time.Now(), AutoBanHits: []protocol.AutoBanHit{*hit}}
		}
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, in, 200, node.Token, &out)
		return out.AutoBan
	}
	if sync(a, revA, nil) != nil {
		t.Fatal("legacy worker received machine-wide rules")
	}
	caps = append(caps, protocol.AutoBanScopeCapability)
	p := sync(a, revA, nil)
	if p == nil || len(p.Rules) != 1 || !slices.Contains(p.ExemptHosts, "control.test") || sync(b, revB, nil) != nil {
		t.Fatalf("unexpected machine policy %+v", p)
	}
	if proxy, ok := p.SiteProxies[site.ID]; !ok || proxy {
		t.Fatal("missing direct site")
	}
	extra := f.site(a.NodeID, "later", 8081)
	revA = f.publish(a.NodeID)
	p = sync(a, revA, nil)
	if _, ok := p.SiteProxies[extra.ID]; !ok {
		t.Fatal("newly published site not automatically included")
	}
	hit := protocol.AutoBanHit{RuleID: p.Rules[0].ID, Client: "198.51.100.7", Started: p.Since, At: p.Since}
	sync(b, revB, &hit)
	sync(a, revA, &hit)
	flush := func() {
		t.Helper()
		if err := f.core.expireBlacklist(time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	flush()
	first := storedNode(f, a.NodeID).DesiredRevision
	snap, err := revision(f.core.db, a.NodeID, first)
	if err != nil || len(snap.BlockedSources) != 1 || snap.BlockedSources[0].Domain != "" || storedNode(f, b.NodeID).DesiredRevision != revB {
		t.Fatalf("machine ban not isolated: %v, %v", snap.BlockedSources, err)
	}

	// Global selects all machines, but the same IP on B has its own ban and expiry.
	rule.Scope, rule.NodeIDs = "global", nil
	save(200)
	p = sync(b, revB, nil)
	if p == nil || sync(a, first, nil) == nil {
		t.Fatal("global policy not distributed")
	}
	hit.RuleID, hit.Started, hit.At = p.Rules[0].ID, p.Since, p.Since
	sync(b, revB, &hit)
	flush()
	second := storedNode(f, b.NodeID).DesiredRevision
	other, err := revision(f.core.db, b.NodeID, second)
	if err != nil || len(other.BlockedSources) != 1 || other.BlockedSources[0].ID == snap.BlockedSources[0].ID || storedNode(f, a.NodeID).DesiredRevision != first {
		t.Fatalf("global policy shared a ban between machines: %v, %v", other.BlockedSources, err)
	}
	f.call("POST", path+"/"+snap.BlockedSources[0].ID+"/release", nil, 200, "", nil)
	if storedNode(f, a.NodeID).DesiredRevision == first || storedNode(f, b.NodeID).DesiredRevision != second {
		t.Fatal("early release must only change machine A")
	}
}

func TestScanPolicyCapabilityAndValidation(t *testing.T) {
	f := newFixture(t)
	n := f.joined("guard")
	site := f.site(n.NodeID, "guard", 8080)
	rev := f.publish(n.NodeID)
	rule := protocol.AutoBanRule{Scan: protocol.SensitiveScan, Scope: "domain", Domain: site.Domains[0], SiteID: site.ID, Source: "direct", Path: "/", Threshold: 3, Window: 300, Minutes: 15}
	save := func(code int) {
		f.call("PUT", "/api/blacklist/auto", protocol.AutoBanPolicy{Mode: "observe", Rules: []protocol.AutoBanRule{rule}}, code, "", nil)
	}
	check := func(legacy bool) {
		caps := []string{protocol.IPBlacklistCapability, protocol.AutoBanCapability, protocol.AutoBanScopeCapability}
		if !legacy {
			caps = append(caps, protocol.ScanCapability)
		}
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Capabilities: caps, AppliedRevision: rev, AttemptedRevision: rev, ConfirmOnline: true}, 200, n.Token, &out)
		if legacy && out.AutoBan != nil || !legacy && (out.AutoBan == nil || len(out.AutoBan.Rules) != 1 || out.AutoBan.Rules[0].Scan != rule.Scan) {
			t.Fatalf("bad policy %+v", out.AutoBan)
		}
	}
	save(200)
	check(true)
	check(false)
	rule = protocol.AutoBanRule{Scan: protocol.MissingScan, Scope: "global", Path: "/", Threshold: 20, Window: 60, Minutes: 15}
	save(200)
	check(true)
	check(false)
	rule.Threshold = 33
	save(400)
	rule.Threshold = 3
	rule.Codes = []int{401}
	save(400)
	rule.Codes = nil
	rule.Scan = "unknown"
	save(400)
}
