package master

import (
	"context"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestLogExportUsesStructuredQueryAndSession(t *testing.T) {
	f := newFixture(t)
	n := f.joined("exporter")
	reportCaps(t, f, n, protocol.LogPageCapability, protocol.LogStructuredCapability)
	input := logQueryInput{
		LogQuery: protocol.LogQuery{Hosts: []string{"Example.test"}},
		NodeIDs:  []string{n.NodeID},
	}
	var task logExportStatus
	f.call("POST", "/api/logs/export", input, 200, "", &task)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var query *protocol.LogQuery
	if err := waitUntil(ctx, time.Millisecond, func() (bool, error) {
		query = f.core.nextLog(n.NodeID, false)
		return query != nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !query.Page || len(query.Hosts) != 1 || query.Hosts[0] != "example.test" {
		t.Fatalf("unexpected export query: %+v", query)
	}
	f.core.finishLog(n.NodeID, protocol.LogResult{ID: query.ID, PageStart: "first-page", Entries: []protocol.LogEntry{
		{Kind: "access", Time: time.Now().UTC(), Host: "example.test", Path: "/fixture", Status: 200},
	}})
	path := "/api/logs/export/" + task.ID
	if err := waitUntil(ctx, time.Millisecond, func() (bool, error) {
		f.call("GET", path, nil, 200, "", &task)
		return task.Status != "running", nil
	}); err != nil {
		t.Fatal(err)
	}
	csv := string(f.call("GET", task.Download, nil, 200, "", nil))
	if task.Rows != 1 || task.Partial || !strings.Contains(csv, "example.test") || !strings.Contains(csv, "/fixture") {
		t.Fatalf("unexpected export output: %+v %s", task, csv)
	}
	// Another login on the same Master cannot fetch an earlier session's export.
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "test-only-password"}, 200, "", nil)
	f.call("GET", task.Download, nil, 404, "", nil)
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
