package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestConditionalDraftWritesAndPartialRename(t *testing.T) {
	f := newFixture(t)
	node := f.joined("drafts")
	site := f.site(node.NodeID, "alpha", 8123)
	path := "/api/services/" + site.ID
	var stale protocol.Site
	f.call("GET", path, nil, 200, "", &stale)
	site.Routes[0].Target = "http://example.test:81"
	site.Domains = append(site.Domains, "alias.test")
	f.call("PUT", path, site, 200, "", &site)
	if site.DraftVersion == "" || site.DraftVersion == stale.DraftVersion {
		t.Fatal("draft token did not change")
	}
	stale.Name = "attempted rename"
	f.call("PUT", path, stale, 409, "", nil)
	f.call("PATCH", path, stale, 409, "", nil)
	f.call("PATCH", path, map[string]string{"name": "renamed", "draftVersion": site.DraftVersion}, 200, "", &site)
	if site.Name != "renamed" || site.Routes[0].Target != "http://example.test:81" || len(site.Domains) != 2 {
		t.Fatal("rename reverted a concurrent change")
	}
	noVersion := site
	noVersion.DraftVersion = ""
	f.call("PUT", path, noVersion, 409, "", nil)
	stored, err := load[protocol.Site](f.core.db, "site", site.ID)
	if err != nil || stored.DraftVersion != "" {
		t.Fatal("API-only draft version persisted")
	}
	snap, err := revision(f.core.db, node.NodeID, f.publish(node.NodeID))
	if err != nil || snap.Sites[0].DraftVersion != "" {
		t.Fatal("draft version leaked into a worker snapshot")
	}
	site.Enabled = false
	f.call("PUT", path, site, 200, "", nil)
	site.Domains = append(site.Domains, "other.test")
	f.call("PUT", path, site, 409, "", nil)
}

func TestCustomServicePreviewAndEmptyRoutes(t *testing.T) {
	f := newFixture(t)
	n := f.joined("preview")
	caps := []string{protocol.ManagedIngressCapability, protocol.LocalIngressCapability}
	publicationAck(f, n, 0, caps...)
	site := protocol.Site{Name: "custom", NodeIDs: []string{n.NodeID}, Domains: []string{"custom.test"}, HTTPPort: 8180, Enabled: true, ManagedIngress: &protocol.ManagedIngress{HTTP: "return 204;"}}
	f.call("POST", "/api/services", site, 200, "", &site)
	if site.Routes == nil || len(site.Routes) != 0 {
		t.Fatal("new custom service needs an empty array")
	}
	rev := f.publish(n.NodeID)
	publicationAck(f, n, rev, caps...)
	// Backfill a legacy row and an old revision with null routes.
	if _, err := f.core.db.Exec("UPDATE objects SET body=json_set(CAST(body AS TEXT),'$.routes',NULL) WHERE kind='site' AND id=?", site.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.core.db.Exec("UPDATE revisions SET body=json_set(CAST(body AS TEXT),'$.sites[0].routes',NULL) WHERE id=?", rev); err != nil {
		t.Fatal(err)
	}
	path := "/api/services/" + site.ID
	for _, url := range []string{"/api/services", "/api/services?view=summary", path, path + "/deployments", path + "/deployments?view=summary"} {
		body := string(f.call("GET", url, nil, 200, "", nil))
		if strings.Contains(body, `"routes":null`) || !strings.Contains(body, `"routes":[]`) {
			t.Fatalf("missing empty array in %s", url)
		}
	}
	site.ManagedIngress.HTTP = "return 201;"
	f.call("PUT", path, site, 200, "", &site)
	var preview struct{ Config, AppliedConfig, ComparisonWarning string }
	f.call("GET", path+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "return 201;") || !strings.Contains(preview.AppliedConfig, "return 204;") || preview.ComparisonWarning != "" {
		t.Fatalf("inaccurate preview: %+v", preview)
	}
	site.ManagedIngress, site.LocalIngress = nil, "legacy/public"
	f.call("PUT", path, site, 200, "", &site)
	f.call("GET", path+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.Config, "public-http.conf") || !strings.Contains(preview.ComparisonWarning, "不可比") {
		t.Fatal("unreadable local content was marked comparable")
	}
	// A missing applied reference must not be represented as an empty text.
	if _, err := f.core.db.Exec("UPDATE revisions SET id=id+100 WHERE id=?", rev); err != nil {
		t.Fatal(err)
	}
	node := storedNode(f, n.NodeID)
	node.DesiredRevision = 0
	if err := put(f.core.db, "node", node.ID, node); err != nil {
		t.Fatal(err)
	}
	f.call("GET", path+"/preview", nil, 200, "", &preview)
	if !strings.Contains(preview.ComparisonWarning, "生效版本") {
		t.Fatal("missing historical revision became a blank comparison")
	}
}
