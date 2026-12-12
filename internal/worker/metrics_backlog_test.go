package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSampleBacklogCatchUpRotationAndOverload(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	path := r.logPath("access")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := newSampler(r)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"siteId":"shop","path":"/","status":200,"ua":"` + strings.Repeat("z", 490) + "\"}\n"
	write := func(n int) {
		if err := os.WriteFile(path, []byte(strings.Repeat(line, n)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(12000)
	a, err := s.collect(r)
	if err != nil || a.LogPendingBytes <= 0 || !s.catchUp || a.LogSkippedBytes != 0 {
		t.Fatalf("%+v %v", a, err)
	}
	for id, pos := range s.cursors {
		pos.PendingSince = time.Now().Unix() - 4
		s.cursors[id] = pos
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	write(10)
	b, err := s.collect(r)
	if err != nil || a.Requests+b.Requests != 12010 || b.LogPendingBytes != 0 || b.LogLagSeconds < 4 {
		t.Fatalf("%+v %+v %v", a, b, err)
	}
	if err := os.Remove(path + ".1"); err != nil {
		t.Fatal(err)
	}
	write(32000)
	c, err := s.collect(r)
	if err != nil || c.LogSkippedBytes == 0 || c.LogPendingBytes < sampleReadBudget || c.LogPendingBytes > 2*sampleReadBudget+65536 {
		t.Fatalf("%+v %v", c, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d, err := s.collect(r)
	if err != nil || d.LogSkippedBytes != c.LogPendingBytes || d.LogPendingBytes != 0 || s.catchUp {
		t.Fatalf("%+v %v", d, err)
	}
	m, ok := mergeMetrics(*c, *d)
	if !ok || m.LogSkippedBytes != c.LogSkippedBytes+d.LogSkippedBytes || m.LogPendingBytes != 0 {
		t.Fatal(m)
	}
}
