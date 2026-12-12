package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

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
