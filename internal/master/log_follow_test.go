package master

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestLogFollowDispatchAndCompatibility(t *testing.T) {
	f := newFixture(t)
	worker := f.joined("worker")
	path := "/api/nodes/" + worker.NodeID + "/logs/follow?kind=worker&limit=2"
	f.call("POST", path, map[string]string{"cursor": ""}, 409, "", nil)
	reportCaps(t, f, worker, protocol.LogFollowCapability)
	f.call("POST", path, map[string]string{"cursor": strings.Repeat("x", protocol.MaxLogCursor+1)}, 400, "", nil)

	logResponse := make(chan protocol.LogResult, 1)
	logError := make(chan error, 1)
	go func() {
		resp, err := f.client.Post(f.server.URL+path, "application/json", strings.NewReader(`{"cursor":"previous"}`))
		if err != nil {
			logError <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			logError <- fmt.Errorf("got HTTP %d", resp.StatusCode)
			return
		}
		var page protocol.LogResult
		if err = json.NewDecoder(resp.Body).Decode(&page); err != nil {
			logError <- err
			return
		}
		logResponse <- page
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitUntil(ctx, 5*time.Millisecond, func() (bool, error) {
		return f.core.nextLog(worker.NodeID) != nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	pending := f.core.nextLog(worker.NodeID)
	if !pending.Follow || pending.Cursor != "previous" || pending.Kind != "worker" || pending.Limit != 2 {
		t.Fatalf("incorrect follow dispatch: %+v", pending)
	}
	f.core.finishLog(worker.NodeID, protocol.LogResult{ID: pending.ID, Cursor: "next", More: true, Gap: true})
	select {
	case page := <-logResponse:
		if page.Cursor != "next" || !page.More || !page.Gap || page.Entries == nil || len(page.Entries) != 0 {
			t.Fatalf("incorrect follow response: %+v", page)
		}
	case err := <-logError:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
