package master

import (
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestDynamicBanHeartbeat(t *testing.T) {
	f := newFixture(t)
	f.core.opts.PublicURL = "https://control.test"
	n := f.joined("openresty")
	var site protocol.Site
	f.call("POST", "/api/services", protocol.Site{Name: "example", Enabled: true, HTTPPort: 8090, Domains: []string{"app.test", "control.test"}, NodeIDs: []string{n.NodeID}, Routes: []protocol.Route{{Path: "/", Target: "http://localhost:8999"}}}, 200, "", &site)
	rev := f.publish(n.NodeID)
	req := protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: rev, AttemptedRevision: rev, ConfirmOnline: true, Capabilities: []string{protocol.AutoBanCapability, protocol.IPBlacklistCapability, protocol.DynamicBanCapability}}
	sync := func() protocol.SyncResponse {
		t.Helper()
		var out protocol.SyncResponse
		f.call("POST", protocol.SyncPath, req, 200, n.Token, &out)
		if out.Snapshot != nil || storedNode(f, n.NodeID).DesiredRevision != rev {
			t.Fatal("dynamic rule caused publication")
		}
		if out.DynamicBans != nil {
			req.DynamicBanTag = out.DynamicBans.Tag
		}
		req.Metrics = nil
		return out
	}
	sync()
	f.call("PUT", "/api/blacklist/auto", protocol.AutoBanPolicy{Mode: "block", Rules: []protocol.AutoBanRule{{SiteID: site.ID, Domain: "app.test", Source: "direct", Path: "/login", Codes: []int{401}, Threshold: 3, Window: 60, Minutes: 480}}}, 200, "", nil)
	p := sync().AutoBan
	req.Metrics = &protocol.Metrics{Time: time.Now(), AutoBanHits: []protocol.AutoBanHit{{Client: "198.51.100.9", RuleID: p.Rules[0].ID, Started: p.Since, At: p.Since, Revision: rev}}}
	sync()
	now := time.Now()
	if err := f.core.expireBlacklist(now); err != nil {
		t.Fatal(err)
	}
	b := sync().DynamicBans
	if b == nil || len(b.Rules) != 1 || b.Rules[0].Domain != "app.test" || b.Rules[0].Until != now.Unix()+28800 || len(b.Exempt) != 1 {
		t.Fatalf("incorrect dynamic bans %+v", b)
	}
	if sync().DynamicBans != nil {
		t.Fatal("repeated unchanged list")
	}
	f.call("POST", "/api/blacklist/auto/"+b.Rules[0].ID+"/release", nil, 200, "", nil)
	if empty := sync().DynamicBans; empty == nil || len(empty.Rules) != 0 {
		t.Fatal("missing revocation")
	}
}
