package master

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestMergedFollowPositionsKeepOnlyLiveCursor(t *testing.T) {
	now := time.Now()
	first := mergedLogs{Positions: map[string]logPosition{}}
	first.merge([]machineLogPage{
		{node: "first", page: protocol.LogResult{Cursor: "first-tail", Entries: []protocol.LogEntry{{Time: now}}}},
		{node: "second", page: protocol.LogResult{Cursor: "second-tail", Entries: []protocol.LogEntry{{Time: now.Add(time.Second)}}}},
	}, 100, true)
	if len(first.Entries) != 2 {
		t.Fatalf("initial tail missed entries: %+v", first)
	}
	for node, position := range first.Positions {
		if position != (logPosition{Cursor: node + "-tail"}) {
			t.Fatalf("live position includes history paging state: %+v", position)
		}
	}

	f := newFixture(t)
	n := f.joined("tail")
	input := logQueryInput{
		LogQuery:  protocol.LogQuery{Follow: true},
		NodeIDs:   []string{n.NodeID},
		Positions: map[string]logPosition{n.NodeID: {Cursor: "old-master-tail", Offset: 3}},
	}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "/api/logs/query", bytes.NewReader(body))
	query, _, err := f.core.parseLogQuery(request)
	if err != nil || query.Positions[n.NodeID] != (logPosition{Cursor: "old-master-tail"}) {
		t.Fatalf("existing live follower could not resume: %+v, %v", query, err)
	}

	next := mergedLogs{Positions: map[string]logPosition{}}
	next.merge([]machineLogPage{
		{node: "first", position: first.Positions["first"], page: protocol.LogResult{Cursor: "next-tail",
			Entries: []protocol.LogEntry{{Time: now.Add(2 * time.Second), Path: "/new"}}}},
		{node: "second", position: first.Positions["second"]},
	}, 100, true)
	if len(next.Entries) != 1 || next.Entries[0].Path != "/new" ||
		next.Positions["first"] != (logPosition{Cursor: "next-tail"}) || next.Positions["second"] != first.Positions["second"] {
		t.Fatalf("incremental live results or cursors are wrong: %+v", next)
	}
}

func TestLogExportRoutesRemoved(t *testing.T) {
	f := newFixture(t)
	f.call("POST", "/api/logs/export", nil, 404, "", nil)
	f.call("GET", "/api/logs/export/old-task/download", nil, 404, "", nil)
	var reports []reportRow
	f.call("GET", "/api/reports?format=csv", nil, 200, "", &reports)
}

func TestMergedLogsResumeUnconsumedMachinePage(t *testing.T) {
	base := time.Unix(100, 0)
	row := func(delta int) protocol.LogEntry {
		return protocol.LogEntry{Time: base.Add(time.Duration(delta) * time.Second)}
	}
	pages := []machineLogPage{
		{node: "a", page: protocol.LogResult{PageStart: "a-start", Cursor: "a-next", More: true, Entries: []protocol.LogEntry{row(5), row(4)}}},
		{node: "b", page: protocol.LogResult{PageStart: "b-start", Entries: []protocol.LogEntry{row(6), row(3)}}},
	}
	result := mergedLogs{Positions: map[string]logPosition{}}
	result.merge(pages, 2, false)
	if len(result.Entries) != 2 || result.Entries[0].NodeID != "b" || result.Entries[1].NodeID != "a" {
		t.Fatalf("logs not merged by timestamp: %+v", result.Entries)
	}
	if !result.More || result.Positions["a"] != (logPosition{Cursor: "a-start", Offset: 1}) ||
		result.Positions["b"] != (logPosition{Cursor: "b-start", Offset: 1}) {
		t.Fatalf("incorrect continuation: %+v", result.Positions)
	}
	for i := range pages {
		pages[i].position = result.Positions[pages[i].node]
	}
	next := mergedLogs{Positions: map[string]logPosition{}}
	next.merge(pages, 2, false)
	if len(next.Entries) != 2 || !next.Entries[0].Time.Equal(row(4).Time) || !next.Entries[1].Time.Equal(row(3).Time) ||
		next.Positions["a"] != (logPosition{Cursor: "a-next"}) || !next.Positions["b"].Done {
		t.Fatalf("missed or duplicated cross-machine logs: %+v", next)
	}
}

func TestPagedLogJobsQueueOnSameMachine(t *testing.T) {
	f := newFixture(t)
	n := f.joined("pager")
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	results := make(chan error, 2)
	offer := func(id string) {
		go func() {
			_, err := f.core.queryNodeLogs(ctx, n.NodeID, protocol.LogQuery{ID: id, Kind: "access", Page: true, Limit: 10})
			results <- err
		}()
		if err := waitUntil(ctx, time.Millisecond, func() (bool, error) {
			f.core.logMu.Lock()
			defer f.core.logMu.Unlock()
			return f.core.logs[id] != nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	offer("first")
	offer("second")
	if job := f.core.nextLog(n.NodeID, false); job == nil || job.ID != "first" {
		t.Fatalf("want FIFO page job: %+v", job)
	}
	if job := f.core.nextLog(n.NodeID, true); job != nil {
		t.Fatalf("second page dispatched before first finished: %+v", job)
	}
	f.core.finishLog(n.NodeID, protocol.LogResult{ID: "first", PageStart: "first-start"})
	if job := f.core.nextLog(n.NodeID, false); job == nil || job.ID != "second" {
		t.Fatalf("second page was not dispatched: %+v", job)
	}
	f.core.finishLog(n.NodeID, protocol.LogResult{ID: "second", PageStart: "second-start"})
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
}

func TestFollowNeedsOneRowPerMachine(t *testing.T) {
	f := newFixture(t)
	ids := []string{f.joined("one").NodeID, f.joined("two").NodeID}
	f.call("POST", "/api/logs/query", logQueryInput{NodeIDs: ids, LogQuery: protocol.LogQuery{Follow: true, Limit: 1}}, 400, "", nil)
}

func TestHistoryMergeWaitsForNextMachineBatch(t *testing.T) {
	stamp := time.Unix(100, 0)
	row := protocol.LogEntry{Time: stamp}
	other := machineLogPage{node: "b", page: protocol.LogResult{PageStart: "b-start",
		Entries: []protocol.LogEntry{row, {Time: stamp.Add(-time.Second)}}}}
	first := mergedLogs{Positions: map[string]logPosition{}}
	first.merge([]machineLogPage{other, {node: "a", position: logPosition{Cursor: "a-start", Offset: 1},
		page: protocol.LogResult{Entries: []protocol.LogEntry{row, row}, More: true, Cursor: "a-next", ScannedUntil: &stamp}}}, 3, false)
	if len(first.Entries) != 1 || first.Entries[0].NodeID != "a" || first.Positions["a"].Cursor != "a-next" ||
		first.Positions["b"] != (logPosition{Cursor: "b-start"}) {
		t.Fatalf("read past a machine's timestamp boundary: %+v", first)
	}
}

func TestHistoryRemainderKeepsMachineBatchAndStopsAtSince(t *testing.T) {
	f := newFixture(t)
	n := f.joined("pager")
	reportCaps(t, f, n, protocol.LogPageCapability)
	since := time.Unix(100, 0)
	body, _ := json.Marshal(logQueryInput{LogQuery: protocol.LogQuery{Limit: 1, Since: since},
		NodeIDs: []string{n.NodeID}, Positions: map[string]logPosition{n.NodeID: {Cursor: "start", Offset: 2}}})
	in, nodes, err := f.core.parseLogQuery(httptest.NewRequest("POST", "/api/logs/query", bytes.NewReader(body)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	done := make(chan mergedLogs, 1)
	go func() { done <- f.core.queryLogs(ctx, in, nodes) }()
	if err := waitUntil(ctx, time.Millisecond, func() (bool, error) {
		return f.core.nextLog(n.NodeID, false) != nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	q := f.core.nextLog(n.NodeID, false)
	if q.Limit != protocol.MaxLogPageEntries || q.Cursor != "start" {
		t.Fatal(q)
	}
	before := since.Add(-time.Second)
	f.core.finishLog(n.NodeID, protocol.LogResult{ID: q.ID, More: true, Cursor: "older", ScanLimited: true,
		ScannedUntil: &before, Entries: []protocol.LogEntry{{Time: since}, {Time: since}, {Time: since, Path: "/last"}}})
	if page := <-done; len(page.Entries) != 1 || page.Entries[0].Path != "/last" || page.More || page.ScanLimited {
		t.Fatal(page)
	}
}
