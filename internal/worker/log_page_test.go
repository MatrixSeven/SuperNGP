package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestLogPageReadDoesNotHoldUpHeartbeats(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	page := startLogPageRead(func() protocol.LogResult {
		close(started)
		<-finish
		return protocol.LogResult{ID: "page-1"}
	})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	<-started
	first, endFirst := page.syncContext(context.Background())
	if first.Err() != nil {
		t.Fatal("a running query canceled the heartbeat")
	}
	endFirst()
	if page.done.Err() != nil {
		t.Fatal("finishing a heartbeat canceled the page reader")
	}
	waiting, endWaiting := page.syncContext(context.Background())
	defer endWaiting()
	close(finish)
	select {
	case <-waiting.Done():
		if page.result.ID != "page-1" {
			t.Fatal("missing completed page")
		}
	case <-time.After(time.Second):
		t.Fatal("a completed page did not interrupt the waiting heartbeat")
	}
}

func TestLogPagesAcrossRotations(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	path := r.logPath("access")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	line := func(n int) string {
		return fmt.Sprintf(`{"time":"2026-12-08T04:00:00Z","siteId":"site","path":"/%d","status":200,"headers":{"User-Agent":"%s"}}`+"\n", n, strings.Repeat("X", 400))
	}
	write := func(file string, contents string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var previous, live strings.Builder
	for i := 1; i <= 6000; i++ {
		if i <= 3000 {
			previous.WriteString(line(i))
		} else {
			live.WriteString(line(i))
		}
	}
	write(path+".1", previous.String())
	write(path, live.String()+strings.TrimSuffix(line(6001), "\n"))
	q := protocol.LogQuery{Page: true, Kind: "access", Limit: 50}
	first := r.query(q)
	if first.PageStart == "" || !first.More {
		t.Fatal("no pagination anchor")
	}
	if err := os.Rename(path+".1", path+".2"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path+".1", os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n" + line(6002)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	write(path, line(6003))
	q.Cursor = first.PageStart
	count := 0
	for expected := 6000; expected > 0; {
		page := r.query(q)
		if page.Error != "" || page.Gap || len(page.Entries) != q.Limit {
			t.Fatalf("page %d: length %d, gap %v, error %s", count, len(page.Entries), page.Gap, page.Error)
		}
		for _, row := range page.Entries {
			if want := fmt.Sprintf("/%d", expected); row.Path != want {
				t.Fatalf("got %s, want %s", row.Path, want)
			}
			expected--
		}
		if page.More != (expected > 0) {
			t.Fatalf("position %d: unexpected continuation", expected)
		}
		q.Cursor = page.Cursor
		count++
	}
	if count != 120 {
		t.Fatalf("got %d pages", count)
	}

	q.CurrentFile = true
	current := r.query(q)
	if current.Error != "" || current.More || len(current.Entries) != 1 || current.Entries[0].Path != "/6003" {
		t.Fatalf("current file query: %+v", current)
	}
	q.Cursor = first.PageStart
	if result := r.query(q); result.Error == "" {
		t.Fatal("cursor was accepted with changed scope")
	}
	q.CurrentFile = false
	if err := os.Remove(path + ".1"); err != nil {
		t.Fatal(err)
	}
	result := r.query(q)
	if result.Error != "" || !result.Gap || len(result.Entries) != 50 || result.Entries[0].Path != "/3000" {
		t.Fatalf("removed snapshot file did not report a gap: %v %s %d", result.Gap, result.Error, len(result.Entries))
	}
}

func TestLogPagesBoundedFilteredSearch(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	path := r.logPath("access")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	contents := `{"time":"2026-12-06T04:00:00Z","path":"/before","status":503}` + "\n" +
		`{"time":"2026-12-07T04:00:00Z","path":"/match","status":503}` + "\n" +
		strings.Repeat("x", logPageReadLimit+logPageBlock) + "\n" +
		`{"time":"2026-12-07T04:00:00Z","path":"/filtered","status":200}` + "\n" +
		`{"time":"2026-12-08T04:00:00Z","path":"/after","status":503}` + "\n"
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	q := protocol.LogQuery{Page: true, Kind: "access", Preset: "5xx", Limit: 15,
		Since: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)}
	first := r.query(q)
	if first.Error != "" || len(first.Entries) != 0 || !first.More || !first.ScanLimited {
		t.Fatalf("expected empty bounded page, got %+v", first)
	}
	q.Cursor = first.Cursor
	last := r.query(q)
	if last.Error != "" || last.More || len(last.Entries) != 1 || last.Entries[0].Path != "/match" {
		t.Fatalf("expected a single matching row after oversized line, got %+v", last)
	}
}

func TestLogSeekContinuesAtLastMatch(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	path := r.logPath("access")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	line := func(i int, status int) string {
		return fmt.Sprintf(`{"time":"2026-12-10T04:00:0%dZ","path":"/Hit/%d","status": %d}`+"\n", i, i, status)
	}
	old := line(1, 503) + line(2, 200) + line(3, 503)
	if err := os.WriteFile(path, []byte(old+line(4, 503)+line(5, 504)), 0600); err != nil {
		t.Fatal(err)
	}
	q := protocol.LogQuery{Kind: "access", Page: true, Limit: 1, Search: "/hit", Status: 503}
	first := r.query(q)
	if len(first.Entries) != 1 || first.Entries[0].Path != "/Hit/4" || !first.More {
		t.Fatal(first)
	}
	q.Cursor, q.Limit = first.Cursor, 2
	next := r.query(q)
	if len(next.Entries) != 2 || next.Entries[0].Path != "/Hit/3" || next.Entries[1].Path != "/Hit/1" ||
		next.ScannedBytes != int64(len(old)) || next.More {
		t.Fatal(next)
	}
}
