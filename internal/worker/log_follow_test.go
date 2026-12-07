package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestLogFollowIncremental(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	path := r.logPath("access")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	line := func(path string, status int) string {
		return fmt.Sprintf(`{"time":"2026-12-07T04:00:00Z","siteId":"shop","path":%q,"status":%d}`+"\n", path, status)
	}
	appendTo := func(path, contents string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.WriteString(contents)
		if closeErr := f.Close(); writeErr != nil || closeErr != nil {
			t.Fatalf("append: %v %v", writeErr, closeErr)
		}
	}
	appendTo(path+".2", line("/outside-window", 200))
	appendTo(path+".1", line("/previous", 200))
	appendTo(path, line("/history", 200))
	q := protocol.LogQuery{Kind: "access", SiteID: "shop", Follow: true, Status: 200, Limit: 2}
	pull := func(paths ...string) protocol.LogResult {
		t.Helper()
		got := r.query(q)
		if got.Error != "" || len(got.Entries) != len(paths) {
			t.Fatalf("%v: %v (%s)", paths, got.Entries, got.Error)
		}
		for i := range paths {
			if got.Entries[i].Path != paths[i] {
				t.Fatalf("entry %d: got %q, want %q", i, got.Entries[i].Path, paths[i])
			}
		}
		return got
	}
	initial := pull("/previous", "/history")
	if initial.Cursor == "" {
		t.Fatal("initial page has no cursor")
	}
	q.Cursor = initial.Cursor
	if idle := pull(); idle.Cursor != "" || idle.More || idle.Gap {
		t.Fatal("idle read retransmitted state or history")
	}

	appendTo(path, line("/filtered", 404))
	filtered := pull()
	if filtered.Cursor == "" {
		t.Fatal("filtered lines must advance the offset")
	}
	q.Cursor = filtered.Cursor
	partial := line("/part", 200)
	appendTo(path, partial[:len(partial)-8])
	if p := pull(); p.Cursor != "" {
		t.Fatal("incomplete line advanced the cursor")
	}
	appendTo(path, partial[len(partial)-8:]+line("/same", 200)+line("/same", 200))
	page := pull("/part", "/same")
	if !page.More || !reflect.DeepEqual(page, pull("/part", "/same")) {
		t.Fatal("a lost response should replay exactly the same page")
	}
	q.Cursor = page.Cursor
	page = pull("/same")
	if page.More {
		t.Fatal("remaining matching row should finish the batch")
	}
	q.Cursor = page.Cursor

	// A replacement live file and late appends to rotated files are both read.
	if err := os.Rename(path+".2", path+".3"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".1", path+".2"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendTo(path+".1", line("/late-first", 200))
	appendTo(path, line("/new-file", 200))
	page = pull("/late-first", "/new-file")
	if page.Gap {
		t.Fatal("normal rename should preserve continuity")
	}
	q.Cursor = page.Cursor
	appendTo(path+".1", line("/late-second", 200))
	appendTo(path+".3", line("/older-late", 200))
	page = pull("/older-late", "/late-second")
	q.Cursor = page.Cursor

	// All generations can turn over while the browser is disconnected.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	appendTo(path, line("/new-generation", 200))
	page = pull("/new-generation")
	if !page.Gap {
		t.Fatal("a missing previous live segment should report a gap")
	}
}

func TestLogFollowBoundedRead(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	if err := os.Mkdir(filepath.Dir(r.logPath("worker")), 0700); err != nil {
		t.Fatal(err)
	}
	q := protocol.LogQuery{Kind: "worker", Follow: true, Limit: 500}
	q.Cursor = r.query(q).Cursor
	if q.Cursor == "" {
		t.Fatal("missing baseline for empty directory")
	}
	// Bad input does not return a cursor or let a different log stream read it.
	if got := r.query(protocol.LogQuery{Kind: "error", Follow: true, Cursor: q.Cursor}); got.Error == "" {
		t.Fatal("cursor accepted for a different log stream")
	}
	long := strings.Repeat("x", 3<<20)
	last := `{"time":"2026-12-07T04:00:00Z","message":"last"}` + "\n"
	if err := os.WriteFile(r.logPath("worker"), []byte(long+"\n"+last), 0600); err != nil {
		t.Fatal(err)
	}
	first := r.query(q)
	if first.Error != "" || !first.More || first.Cursor == "" || len(first.Entries) != 0 {
		t.Fatalf("expected a bounded scan: %+v", first)
	}
	q.Cursor = first.Cursor
	second := r.query(q)
	if second.Error != "" || second.More || len(second.Entries) != 1 || second.Entries[0].Message != "last" {
		t.Fatalf("expected only the complete record following a malformed line: %+v", second)
	}
}
