package worker

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"time"

	"path/filepath"
	"super-ngp/internal/protocol"
	"testing"
)

func TestSamplerCountsFirstAccessAfterPublishAndSkipsHistoricalRows(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(r.Dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	fresh, err := newSampler(r)
	if err != nil {
		t.Fatal(err)
	}
	const line = `{"time":"2026-12-06T10:00:00Z","kind":"access","siteId":"one","status":503,"seconds":0.01,"bytes":99}` + "\n"
	if err := os.WriteFile(r.logPath("access"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := fresh.collect(r)
	if err != nil {
		t.Fatal(err)
	}
	if m.Requests != 1 || len(m.Sites) != 1 || m.Sites[0].Errors5xx != 1 || m.Sites[0].Bytes != 99 {
		t.Fatalf("first event missing: %+v", m)
	}
	restarted, err := newSampler(r)
	if err != nil {
		t.Fatal(err)
	}
	if m, e := restarted.collect(r); e != nil || len(m.Sites) != 0 {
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
	if m, e := restarted.collect(r); e != nil || len(m.Sites) != 1 || m.Sites[0].Requests != 1 {
		t.Fatalf("new rows lost after restart: %+v", m)
	}
}

func metricLine(t *testing.T, f *os.File, status int) {
	t.Helper()
	_, err := fmt.Fprintf(f, "{\"time\":\"2026-12-06T10:00:00Z\",\"kind\":\"access\",\"siteId\":\"shop\",\"status\":%d,\"seconds\":0.01,\"bytes\":20}\n", status)
	if err != nil {
		t.Fatal(err)
	}
}
func TestRotationKeepsLateOldWritesAndNewFileOffsetsAcrossRestart(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	if e := os.Mkdir(filepath.Join(r.Dir, "logs"), 0700); e != nil {
		t.Fatal(e)
	}
	box, e := openMetrics(r)
	if e != nil {
		t.Fatal(e)
	}
	old, e := os.OpenFile(r.logPath("access"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer old.Close()
	metricLine(t, old, 200)
	if e := box.capture(r); e != nil {
		t.Fatal(e)
	}
	first := *box.first()
	if first.Requests != 1 {
		t.Fatal("initial sample lost")
	}
	if e := os.Rename(old.Name(), old.Name()+".1"); e != nil {
		t.Skipf("filesystem does not rename open log: %v", e)
	}
	fresh, e := os.OpenFile(old.Name(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	metricLine(t, old, 503)
	metricLine(t, fresh, 404)
	if e := box.capture(r); e != nil {
		t.Fatal(e)
	}
	metricLine(t, old, 200)
	if e := box.capture(r); e != nil {
		t.Fatal(e)
	}
	// Simulate a Master receipt lost on the network and an agent restart.
	restored, e := openMetrics(r)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(first, *restored.first()) {
		t.Fatal("retry mutated the in-flight sample")
	}
	if e := restored.acknowledge(first.Time); e != nil {
		t.Fatal(e)
	}
	total := int64(0)
	var errs4, errs5, bytes int64
	for restored.first() != nil {
		m := restored.first()
		for _, s := range m.Sites {
			total += s.Requests
			errs4 += s.Errors4xx
			errs5 += s.Errors5xx
			bytes += s.Bytes
		}
		if e := restored.acknowledge(m.Time); e != nil {
			t.Fatal(e)
		}
	}
	if total != 3 || errs4 != 1 || errs5 != 1 || bytes != 60 {
		t.Fatalf("rotated increments requests=%d 4xx=%d 5xx=%d bytes=%d", total, errs4, errs5, bytes)
	}
	// Requests logged with the controller down must survive a later cold start.
	metricLine(t, fresh, 200)
	again, e := openMetrics(r)
	if e != nil {
		t.Fatal(e)
	}
	if e := again.capture(r); e != nil {
		t.Fatal(e)
	}
	if again.first().Requests != 1 {
		t.Fatalf("cold-start delta=%d", again.first().Requests)
	}
}
func TestRotatedRetentionDoesNotDeleteUncountedRows(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	r.state.LogPolicy = protocol.LogPolicy{KeepFiles: 1, MaxMegabytes: 1}
	if e := os.Mkdir(filepath.Join(r.Dir, "logs"), 0700); e != nil {
		t.Fatal(e)
	}
	meter, e := newSampler(r)
	if e != nil {
		t.Fatal(e)
	}
	base := r.logPath("access")
	for _, n := range []int{2, 4} {
		f, e := os.Create(fmt.Sprintf("%s.%d", base, n))
		if e != nil {
			t.Fatal(e)
		}
		metricLine(t, f, 200)
		f.Close()
	}
	if e := r.rotate(meter); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(base + ".4"); e != nil {
		t.Fatal("unread segment deleted before counting")
	}
	m, e := meter.collect(r)
	if e != nil || m.Requests != 2 {
		t.Fatal("missing pre-rotation backlog", e)
	}
	if e := r.rotate(meter); e != nil {
		t.Fatal(e)
	}
	for _, n := range []int{2, 4} {
		if _, e := os.Stat(fmt.Sprintf("%s.%d", base, n)); !os.IsNotExist(e) {
			t.Fatal("obsolete segment survived smaller retention", e)
		}
	}
}
func TestOfflineHistoryCompactsWithoutMutatingFirstOrLosingCounts(t *testing.T) {
	start := time.Date(2026, 11, 15, 1, 0, 0, 0, time.UTC)
	var queue []protocol.Metrics
	for i := 0; i <= 3*24*60; i++ {
		m := protocol.Metrics{Time: start.Add(time.Duration(i) * time.Minute), Requests: 1, Sites: []protocol.SiteMetrics{{SiteID: "one", Requests: 1, Errors5xx: 1, Bytes: 23, SumLatencyMS: 7}}}
		queue = queueMetrics(queue, m)
	}
	if !queue[0].Time.Equal(start) || queue[0].Requests != 1 || len(queue) > 174 {
		t.Fatalf("in-flight or history invalid: buckets=%d", len(queue))
	}
	var requests, siteRequests, bytes, serverErrs int64
	var ms float64
	for i, q := range queue {
		if i > 0 && !q.Time.After(queue[i-1].Time) {
			t.Fatal("queue order changed")
		}
		requests += q.Requests
		for _, s := range q.Sites {
			siteRequests += s.Requests
			bytes += s.Bytes
			ms += s.SumLatencyMS
			serverErrs += s.Errors5xx
		}
	}
	if requests != 4321 || siteRequests != requests || serverErrs != requests || bytes != requests*23 || ms != float64(requests*7) {
		t.Fatalf("outage counts changed: %d %d %d %.1f", requests, siteRequests, bytes, ms)
	}
}

func TestRealNginxRotationCountsStaticAndCompletedSSE(t *testing.T) {
	r, _ := testRuntime(t)
	port := testPort(t)
	assets := t.TempDir()
	if e := os.WriteFile(filepath.Join(assets, "app.css"), []byte("body{}"), 0644); e != nil {
		t.Fatal(e)
	}
	finish := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: open\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-finish:
			case <-req.Context().Done():
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	snap := protocol.Snapshot{Revision: 1, LogPolicy: protocol.LogPolicy{Enabled: true, MaxMegabytes: 1, KeepFiles: 2}, Sites: []protocol.Site{
		{ID: "files", Domains: []string{"files.test"}, Enabled: true, HTTPPort: port, Routes: []protocol.Route{{Path: "/", Type: "static", StaticPath: assets}}},
		{ID: "events", Domains: []string{"events.test"}, Enabled: true, HTTPPort: port, Routes: []protocol.Route{{Path: "/events", Target: backend.URL, SSE: true}}},
		{ID: "traffic", Domains: []string{"traffic.test"}, Enabled: true, HTTPPort: port, Routes: []protocol.Route{{Path: "/", Target: backend.URL}}},
	}}
	if e := r.Apply(snap); e != nil {
		t.Fatal(e)
	}
	box, e := openMetrics(r)
	if e != nil {
		t.Fatal(e)
	}
	cli := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}
	defer cli.CloseIdleConnections()
	fetch := func(host, path string) (*http.Response, error) {
		req, e := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if e != nil {
			return nil, e
		}
		req.Host = host
		return cli.Do(req)
	}
	text := func(host, path string, want int) error {
		res, e := fetch(host, path)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			return fmt.Errorf("%s returned %d", host, res.StatusCode)
		}
		_, e = io.Copy(io.Discard, res.Body)
		return e
	}
	if e := text("files.test", "/app.css", 200); e != nil {
		t.Fatal(e)
	}
	stream, e := fetch("events.test", "/events")
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Body.Close()
	streamReader := bufio.NewReader(stream.Body)
	if line, e := streamReader.ReadString('\n'); e != nil || line != "data: open\n" {
		t.Fatal("missing initial SSE event", e)
	}
	if e := box.capture(r); e != nil {
		t.Fatal(e)
	}
	if box.first().Requests != 1 {
		t.Fatalf("open stream counted before completion: %d", box.first().Requests)
	}
	prefix := "/" + strings.Repeat("x", 3200)
	const initial = 330
	const extra = 75
	for i := 0; i < initial; i++ {
		if e := text("traffic.test", prefix, 204); e != nil {
			t.Fatal(e)
		}
	}
	if info, e := os.Stat(r.logPath("access")); e != nil || info.Size() < 1<<20 {
		t.Fatal("fixture did not reach rotation threshold", e)
	}
	if e := box.capture(r); e != nil {
		t.Fatal(e)
	}
	trafficDone := make(chan error, 1)
	go func() {
		for i := 0; i < extra; i++ {
			if e := text("traffic.test", prefix, 204); e != nil {
				trafficDone <- e
				return
			}
		}
		trafficDone <- nil
	}()
	if e := r.rotate(box.sampler); e != nil {
		t.Fatal(e)
	}
	if e := <-trafficDone; e != nil {
		t.Fatal(e)
	}
	close(finish)
	if _, e := io.Copy(io.Discard, streamReader); e != nil {
		t.Fatal(e)
	}
	if e := text("files.test", "/app.css", 200); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(r.logPath("access") + ".1"); e != nil {
		t.Fatal("no rotated nginx log", e)
	}
	totals := map[string]int64{}
	var node int64
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if e := box.capture(r); e != nil {
			t.Fatal(e)
		}
		for box.first() != nil {
			m := box.first()
			node += m.Requests
			for _, s := range m.Sites {
				totals[s.SiteID] += s.Requests
			}
			if e := box.acknowledge(m.Time); e != nil {
				t.Fatal(e)
			}
		}
		if node >= initial+extra+3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if totals["files"] != 2 || totals["events"] != 1 || totals["traffic"] != initial+extra || node != initial+extra+3 {
		t.Fatalf("Nginx rotation changed counts: total=%d sites=%v", node, totals)
	}
}
