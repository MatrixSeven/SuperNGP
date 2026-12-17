package master

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestReportReaderYieldsControlAndKeepsTimestampTies(t *testing.T) {
	f := newFixture(t)
	s := f.core
	now := time.Now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < 2080; i++ {
		if _, err := tx.Exec("INSERT INTO samples(worker,time,body) VALUES(?,?,?)", fmt.Sprint(i%20), now-int64(i/20), []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reportDB.Exec("DELETE FROM samples WHERE 0"); err == nil {
		t.Fatal("report reader allowed writes")
	}
	seen := map[string]bool{}
	err = s.scanSamples(t.Context(), now-200, now, "", func(node string, ms int64, raw []byte) error {
		if len(seen) == 0 {
			// A paused report must not occupy the only connection used by heartbeats.
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err := s.db.ExecContext(ctx, "INSERT INTO samples(worker,time,body) VALUES('live',?,?)", now+1, []byte("{}")); err != nil {
				return err
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
			if w.Code != 200 {
				return fmt.Errorf("readiness status %d", w.Code)
			}
		}
		key := fmt.Sprintf("%s/%d", node, ms)
		if seen[key] {
			return fmt.Errorf("duplicate %s", key)
		}
		seen[key] = true
		return nil
	})
	if err != nil || len(seen) != 2080 {
		t.Fatalf("rows %d: %v", len(seen), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.scanSamples(ctx, 0, now, "live", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReportRetentionQuietAndMissing(t *testing.T) {
	f := newFixture(t)
	node := f.joined("reader")
	site := f.site(node.NodeID, "quiet", 8123)
	end := time.Now().UnixMilli()
	for i := 0; i < 7; i++ {
		if _, err := f.core.db.Exec("INSERT INTO samples(worker,time,body) VALUES(?,?,?)", node.NodeID, end-int64(i)*86400000, []byte(`{"requests":864000}`)); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"7d", "30d", "90d"} {
		var reports []reportRow
		f.call("GET", "/api/reports?group=node&range="+key, nil, 200, "", &reports)
		if len(reports) != 1 || reports[0].WindowSeconds != 604800 || reports[0].RequestsPerSecond != 10 || !reports[0].Incomplete {
			t.Fatalf("%s: %+v", key, reports)
		}
	}
	var rows []reportRow
	f.call("GET", "/api/reports?group=service&range=1h", nil, 200, "", &rows)
	if rows[0].ID != site.ID || rows[0].Requests != 0 || rows[0].FirstSample == 0 || !rows[0].Incomplete {
		t.Fatalf("sparse quiet service %+v", rows)
	}
	spans := sampleSpans{}
	nodes := map[string]bool{node.NodeID: true}
	coverage := func() reportCoverage { return spans.coverage(nodes, end, time.Hour, time.Hour) }
	if !coverage().Incomplete || coverage().FirstSample != 0 {
		t.Fatal("missing reported as idle")
	}
	for ms := end - 3600000; ms <= end; ms += 60000 {
		spans.record(node.NodeID, ms, 0, 0)
	}
	if coverage().Incomplete {
		t.Fatal("continuous idle telemetry incomplete")
	}
	spans.record(node.NodeID, end, 123, 456)
	if c := coverage(); !c.Incomplete || c.SkippedBytes != 123 || c.PendingBytes != 456 {
		t.Fatal(c)
	}
}

func TestLiveLogBudgetRedistributesAndPinsHistory(t *testing.T) {
	ids := []string{"hot", "b", "c", "d", "e", "f"}
	positions := map[string]logPosition{}
	backlog, total := 0, 0
	for i := 0; i < 60; i++ {
		quota := followLimits(100, ids, positions)
		sum := 0
		for _, id := range ids {
			if quota[id] < 1 {
				t.Fatal("cold reader starved")
			}
			sum += quota[id]
		}
		if sum != 100 {
			t.Fatal(sum)
		}
		backlog += 50
		n := min(backlog, quota["hot"])
		total += n
		backlog -= n
		out := mergedLogs{Positions: positions}
		out.merge([]machineLogPage{{node: "hot", page: protocol.LogResult{Cursor: "next", More: backlog > 0}}}, 100, true)
	}
	if total != 3000 || backlog != 0 {
		t.Fatalf("read %d, pending %d", total, backlog)
	}
	history := mergedLogs{Positions: map[string]logPosition{}}
	history.merge([]machineLogPage{{node: "hot", page: protocol.LogResult{PageStart: "fixed", Cursor: "older", More: true, Entries: []protocol.LogEntry{{Path: "/1"}}}}}, 1, false)
	if history.Starts["hot"].Cursor != "fixed" || history.Positions["hot"].Cursor != "older" {
		t.Fatal(history)
	}
}

func TestTopologyReportSeparatesWorkers(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("a"), f.joined("b")
	site := f.site(a.NodeID, "shared", 8123)
	now := time.Now().UTC()
	for node, count := range map[string]int{a.NodeID: 3, b.NodeID: 8} {
		body := fmt.Sprintf(`{"time":%q,"sites":[{"siteId":%q,"requests":%d,"bytes":%d}]}`, now.Format(time.RFC3339Nano), site.ID, count, count*100)
		if _, err := f.core.db.Exec("INSERT INTO samples(worker,time,body) VALUES(?,?,?)", node, now.UnixMilli(), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	var rows []reportRow
	f.call("GET", "/api/reports?group=topology&range=1h", nil, 200, "", &rows)
	if len(rows) != 2 || rows[0].NodeID != b.NodeID || rows[0].Requests != 8 || rows[1].NodeID != a.NodeID || rows[1].Bytes != 300 {
		t.Fatalf("per worker %+v", rows)
	}
	rows = nil
	f.call("GET", "/api/reports?group=service&range=1h", nil, 200, "", &rows)
	if len(rows) != 1 || rows[0].Requests != 11 || rows[0].NodeID != "" {
		t.Fatalf("service total %+v", rows)
	}
	var points []seriesPoint
	f.call("GET", "/api/metrics/series?group=service&range=1h&id="+site.ID+"&nodeId="+a.NodeID, nil, 200, "", &points)
	if len(points) != 1 || points[0].Requests != 3 {
		t.Fatalf("per worker trend %+v", points)
	}
}
