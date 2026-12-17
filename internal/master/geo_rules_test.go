package master

import (
	"net/netip"
	"os"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestGeoScopeAndControlHost(t *testing.T) {
	rules := []networkList{
		{ID: "region_global", Policy: &geoPolicy{Scope: "global", ControlHost: "control.test"}},
		{ID: "region_node", Policy: &geoPolicy{Scope: "node", Target: "machine"}},
		{ID: "region_site", Policy: &geoPolicy{Scope: "site", Target: "demo", Drop: true}},
	}
	for _, tc := range []struct{ site, node, want string }{
		{"demo", "machine", "region_site"},
		{"demo", "other", "region_site"},
		{"blog", "machine", "region_node"},
		{"blog", "other", "region_global"},
		{"control", "other", ""},
	} {
		site := protocol.Site{ID: tc.site, Domains: []string{tc.site + ".test"}, Protection: &protocol.Protection{Lists: []protocol.NetworkRef{{ID: "manual"}}}}
		applyGeoRule(&site, tc.node, rules)
		if site.Protection.Lists[0].ID != "manual" || regionRef(site).ID != tc.want {
			t.Fatal(tc, site.Protection.Lists)
		}
		if regionRef(site).Drop != (tc.want == "region_site") {
			t.Fatal(tc)
		}
	}
}

func TestGeoRuleDraftAndPublish(t *testing.T) {
	path := os.Getenv("NGP_TEST_MMDB")
	if path == "" {
		t.Skip("no real database configured")
	}
	f := newFixture(t)
	if err := os.Symlink(path, f.core.geoIPPath()); err != nil {
		t.Fatal(err)
	}
	n := f.joined("demo")
	caps := []string{protocol.ProtectionCapability, protocol.IPBlacklistCapability}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Capabilities: caps, ConfirmOnline: true}, 200, n.Token, nil)
	site := f.site(n.NodeID, "demo", 8080)
	first := f.publish(n.NodeID)
	var rule networkList
	url := "/api/geo-rules"
	input := networkList{Policy: &geoPolicy{Scope: "global", Mode: "allow", BlockUnknown: true}, Regions: []string{"CN", "US"}}
	f.call("POST", url, input, 200, "", &rule)
	f.call("POST", url, input, 409, "", nil)
	if !strings.HasPrefix(rule.ID, "region_") || rule.Count == 0 {
		t.Fatal(rule)
	}
	var manual []networkList
	f.call("GET", "/api/network-lists", nil, 200, "", &manual)
	if len(manual) != 0 {
		t.Fatal("leaked automatic network")
	}
	f.call("DELETE", "/api/network-lists/"+rule.ID, nil, 404, "", nil)
	f.call("GET", protocol.NetworkFilePath+rule.Digest, nil, 404, n.Token, nil)
	var plans []publicationPlan
	f.call("GET", "/api/publish/status", nil, 200, "", &plans)
	if plans[0].DesiredRevision != first || plans[0].Action != "publish" || plans[0].Changes[0].Details[0] != "地区访问控制" {
		t.Fatal(plans)
	}
	second := f.publish(n.NodeID)
	body := string(f.call("GET", protocol.NetworkFilePath+rule.Digest, nil, 200, n.Token, nil))
	if !strings.Contains(body, "::/1 1;") || !strings.Contains(body, " 0;") {
		t.Fatal("invalid whitelist")
	}
	input.Policy = &geoPolicy{Scope: "site", Target: site.ID, Mode: "deny", Drop: true}
	input.Regions = []string{"CN/Guangdong"}
	f.call("PUT", url+"/"+rule.ID, input, 200, "", &rule)
	f.call("POST", "/api/nodes/"+n.NodeID+"/publish", nil, 409, "", nil)
	old, err := activeNode(f.core.db, n.NodeID)
	if err != nil || old.DesiredRevision != second {
		t.Fatal("draft affected live version")
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: n.NodeID, Capabilities: append(caps, protocol.GeoDropCapability), ConfirmOnline: true}, 200, n.Token, nil)
	snap, err := revision(f.core.db, n.NodeID, f.publish(n.NodeID))
	if err != nil || !regionRef(snap.Sites[0]).Drop {
		t.Fatal("missing 444", err)
	}
	f.call("DELETE", url+"/"+rule.ID, nil, 200, "", nil)
	snap, err = revision(f.core.db, n.NodeID, f.publish(n.NodeID))
	if err != nil || snap.Sites[0].Protection != nil {
		t.Fatal("failed to remove rule", err)
	}
}

func TestGeoUnknownModes(t *testing.T) {
	path := os.Getenv("NGP_TEST_MMDB")
	if path == "" {
		t.Skip("no real database configured")
	}
	s := &Server{opts: Options{DataDir: t.TempDir()}}
	if err := os.Symlink(path, s.geoIPPath()); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"allow", "deny"} {
		for _, unknown := range []bool{false, true} {
			item := networkList{Policy: &geoPolicy{Mode: mode, BlockUnknown: unknown}, Regions: []string{"CN"}}
			ranges, err := s.readNetworks(t.Context(), item)
			if err != nil {
				t.Fatal(err)
			}
			data, _, err := ranges.geoFile(unknown)
			if err != nil {
				t.Fatal(err)
			}
			for _, ip := range []string{"223.5.5.5", "8.8.8.8", "192.168.1.1", "2400:3200::1", "2001:4860:4860::8888", "::1"} {
				addr := netip.MustParseAddr(ip)
				blocked := unknown
				for _, p := range ranges {
					if p.Contains(addr) {
						blocked = !unknown
						break
					}
				}
				want := unknown
				if publicGeoIP(addr) {
					want = (mode == "deny") == (ip == "223.5.5.5" || ip == "2400:3200::1")
				}
				if blocked != want {
					t.Fatalf("%s unknown=%v ip=%s blocked=%v", mode, unknown, ip, blocked)
				}
			}
			t.Log(mode, unknown, len(ranges), len(data))
			if dir := os.Getenv("NGP_TEST_GEO_DIR"); dir != "" {
				suffix := "-pass"
				if unknown {
					suffix = "-block"
				}
				if err := os.WriteFile(dir+"/"+mode+suffix+".geo", data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
