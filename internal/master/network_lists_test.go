package master

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestNetworkFeed(t *testing.T) {
	n, err := parseFeed(strings.NewReader("# comment\n1.0.0.128/25\n1.0.0.0/25 ; note\n1.0.0.7\n2001:db8::/32\n"))
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := n.file()
	if err != nil || string(data) != "1.0.0.0/24 1;\n2001:db8::/32 1;\n" {
		t.Fatalf("%s %v", data, err)
	}
	for _, bad := range []string{"0.0.0.0/0", "::/0", "2001::3/32", "<html>", "1.2.3.4 1;"} {
		if _, err := parseFeed(strings.NewReader(bad)); err == nil {
			t.Error(bad)
		}
	}
}

// Set NGP_TEST_MMDB and NGP_TEST_GEO_DIR to produce native geo fixtures.
func TestRegionDataset(t *testing.T) {
	path := os.Getenv("NGP_TEST_MMDB")
	if path == "" {
		t.Skip("no real database configured")
	}
	db, info, err := openGeoIP(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, keys := range []string{"CN/Guangdong", "CN", "US,JP"} {
		start := time.Now()
		n, err := regionNetworks(t.Context(), db, strings.Split(keys, ","))
		if err != nil {
			t.Fatal(err)
		}
		data, _, err := n.file()
		if err != nil {
			t.Fatal(err)
		}
		t.Log(info.Type, info.Size, keys, len(n), len(data), time.Since(start))
		if dir := os.Getenv("NGP_TEST_GEO_DIR"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, strings.NewReplacer("/", "-", ",", "-").Replace(keys)+".geo"), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestNetworkListPublish(t *testing.T) {
	f := newFixture(t)
	node := f.joined("network")
	other := f.joined("no-access")
	db := f.core.db
	item := networkList{ID: "feed", Name: "Test", URL: "https://127.0.0.1/deny", Daily: true}
	store := func(body string) {
		t.Helper()
		entries, err := parseFeed(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if err = f.core.storeNetworks(&item, entries); err != nil {
			t.Fatal(err)
		}
	}
	store("192.0.2.0/24")
	site := f.site(node.NodeID, "net", 8080)
	site.Protection = &protocol.Protection{Lists: []protocol.NetworkRef{{ID: item.ID, Digest: "ignored"}}}
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/nodes/"+node.NodeID+"/publish", nil, 409, "", nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, Capabilities: []string{protocol.ProtectionCapability, protocol.IPBlacklistCapability}, ConfirmOnline: true}, 200, node.Token, nil)
	first := f.publish(node.NodeID)
	f.site(other.NodeID, "other", 8081)
	f.publish(other.NodeID)
	url := protocol.NetworkFilePath + item.Digest
	f.call("GET", url, nil, 401, "", nil)
	f.call("GET", url, nil, 404, other.Token, nil)
	if data := f.call("GET", url, nil, 200, node.Token, nil); string(data) != "192.0.2.0/24 1;\n" {
		t.Fatalf("invalid data: %q", data)
	}
	f.call("DELETE", "/api/network-lists/"+item.ID, nil, 409, "", nil)
	f.call("POST", "/api/network-lists/"+item.ID+"/refresh", nil, 400, "", nil)
	site.HTTPPort = 9090
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	store("192.0.2.0/24")
	n, err := activeNode(db, node.NodeID)
	if err != nil || n.DesiredRevision != first {
		t.Fatal("published unchanged list", err)
	}
	store("198.51.100.0/24")
	n, err = activeNode(db, node.NodeID)
	if err != nil || n.DesiredRevision == first {
		t.Fatal("did not publish changed list", err)
	}
	snap, err := revision(db, node.NodeID, n.DesiredRevision)
	if err != nil || len(snap.Sites) != 1 || snap.Sites[0].HTTPPort != 8080 || snap.Sites[0].Protection.Lists[0].Digest != item.Digest {
		t.Fatal("draft leaked or stale list", err)
	}
	f.call("GET", url, nil, 404, node.Token, nil)
	f.call("POST", "/api/nodes/"+node.NodeID+"/rollback", map[string]int64{"revision": first}, 200, "", nil)
	f.call("GET", url, nil, 200, node.Token, nil)
}
