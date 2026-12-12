package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestDomainNotesStayOnMasterAndFollowBindings(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	site := f.site(node.NodeID, "primary", 8193)
	sibling := "sibling.test"
	site.Domains = append(site.Domains, sibling)
	path := "/api/services/" + site.ID
	f.call("PUT", path, site, 200, "", &site)
	published := f.publish(node.NodeID)

	notesPath := path + "/domain-notes"
	save := func(host, note string, status int) {
		t.Helper()
		f.call("PUT", notesPath, map[string]string{"domain": host, "note": note}, status, "", nil)
	}
	readNotes := func() map[string]string {
		t.Helper()
		var notes map[string]string
		f.call("GET", notesPath, nil, 200, "", &notes)
		return notes
	}
	save(strings.ToUpper(site.Domains[0]), " 图片分发入口 ", 200)
	save(sibling, "站点说明", 200)
	save("unbound.test", "无效绑定", 404)
	save(sibling, strings.Repeat("字", 241), 400)
	if notes := readNotes(); len(notes) != 2 || notes[site.Domains[0]] != "图片分发入口" || notes[sibling] != "站点说明" {
		t.Fatalf("unexpected notes: %+v", notes)
	}
	var current Node
	f.call("GET", "/api/nodes/"+node.NodeID, nil, 200, "", &current)
	if current.DesiredRevision != published {
		t.Fatalf("editing metadata changed desired revision: got %d, want %d", current.DesiredRevision, published)
	}

	// Normal service edits keep existing notes and discard notes for removed bindings.
	site.Name = "renamed"
	site.Domains = site.Domains[:1]
	f.call("PUT", path, site, 200, "", nil)
	if notes := readNotes(); len(notes) != 1 || notes[site.Domains[0]] != "图片分发入口" {
		t.Fatalf("unexpected notes after editing service: %+v", notes)
	}
	save(site.Domains[0], "", 200)
	if notes := readNotes(); len(notes) != 0 {
		t.Fatalf("cleared note still present: %+v", notes)
	}

	var draft protocol.Site
	f.call("POST", "/api/services", protocol.Site{
		Name: "Unpublished", Enabled: true, Domains: []string{"unpublished.test"}, HTTPPort: 8194,
		Routes: []protocol.Route{{Path: "/", Target: "http://127.0.0.1:9000"}},
	}, 200, "", &draft)
	draftPath := "/api/services/" + draft.ID
	f.call("PUT", draftPath+"/domain-notes", map[string]string{"domain": "unpublished.test", "note": "临时备注"}, 200, "", nil)
	f.call("DELETE", draftPath, nil, 200, "", nil)
	if notes, err := loadDomainNotes(f.core.db, draft.ID); err != nil || len(notes) != 0 {
		t.Fatalf("deleted service notes: %+v, err=%v", notes, err)
	}
}
