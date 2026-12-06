package worker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSamplerCountsFirstAccessAfterPublishAndSkipsHistoricalRows(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(r.Dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	fresh := newSampler(r)
	const line = `{"time":"2026-12-06T10:00:00Z","kind":"access","siteId":"one","status":503,"seconds":0.01,"bytes":99}` + "\n"
	if err := os.WriteFile(r.logPath("access"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	m := fresh.collect(r)
	if m.Requests != 1 || len(m.Sites) != 1 || m.Sites[0].Errors5xx != 1 || m.Sites[0].Bytes != 99 {
		t.Fatalf("first event missing: %+v", m)
	}
	restarted := newSampler(r)
	if m := restarted.collect(r); len(m.Sites) != 0 {
		t.Fatalf("historical rows replayed: %+v", m.Sites)
	}
	f, err := os.OpenFile(r.logPath("access"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(line); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if m := restarted.collect(r); len(m.Sites) != 1 || m.Sites[0].Requests != 1 {
		t.Fatalf("new rows lost after restart: %+v", m)
	}
}
