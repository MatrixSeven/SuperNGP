package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestAgentRenegotiatesCompactHeartbeat(t *testing.T) {
	bin := os.Getenv("NGP_TEST_NGINX")
	if bin == "" {
		t.Skip("set NGP_TEST_NGINX to run the Agent")
	}
	want := []struct {
		path, logID string
		code        int
		out         protocol.SyncResponse
	}{
		{protocol.SyncPath, "", 200, protocol.SyncResponse{CompactHeartbeat: true, LogQuery: &protocol.LogQuery{ID: "first", Kind: "worker"}}},
		{protocol.HeartbeatPath, "first", 200, protocol.SyncResponse{NeedNodeInfo: true}},
		{protocol.SyncPath, "first", 200, protocol.SyncResponse{CompactHeartbeat: true, LogQuery: &protocol.LogQuery{ID: "second", Kind: "worker"}}},
		{protocol.HeartbeatPath, "second", 404, protocol.SyncResponse{}},
		{protocol.SyncPath, "second", 200, protocol.SyncResponse{}},
		{protocol.SyncPath, "", 200, protocol.SyncResponse{}},
	}
	type received struct {
		path, auth string
		body       protocol.SyncRequest
		err        error
	}
	var calls atomic.Int32
	requests := make(chan received, len(want))
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(want) {
			http.NotFound(w, r)
			return
		}
		var in protocol.SyncRequest
		err := json.NewDecoder(r.Body).Decode(&in)
		requests <- received{r.URL.Path, r.Header.Get("Authorization"), in, err}
		w.WriteHeader(want[i].code)
		_ = json.NewEncoder(w).Encode(want[i].out)
	}))
	defer control.Close()
	dir := t.TempDir()
	if err := writeJSON(filepath.Join(dir, "identity.json"), identity{Master: control.URL, NodeID: "node", Token: "test-token", Nginx: bin}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- Agent(ctx, dir, "current") }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var tag string
	for i, expected := range want {
		select {
		case req := <-requests:
			if req.err != nil || req.path != expected.path || req.auth != "Bearer test-token" || req.body.NodeID != "node" {
				t.Fatalf("unexpected request %d: %+v", i, req)
			}
			var logID string
			if req.body.Logs != nil {
				logID = req.body.Logs.ID
			}
			if logID != expected.logID {
				t.Fatalf("request %d log reply = %q, want %q", i, logID, expected.logID)
			}
			if req.path == protocol.SyncPath {
				if req.body.Version != "current" || req.body.NginxVersion == "" || !slices.Contains(req.body.Capabilities, protocol.CompactHeartbeatCapability) {
					t.Fatalf("missing machine metadata: %+v", req.body)
				}
				tag = protocol.NodeInfoTag(req.body.Version, req.body.NginxVersion, req.body.Capabilities)
			} else if req.body.NodeInfoTag != tag || req.body.Version != "" || req.body.NginxVersion != "" || len(req.body.Capabilities) > 0 {
				t.Fatalf("unexpected metadata on compact heartbeat: %+v", req.body)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for request %d", i)
		}
	}
}
