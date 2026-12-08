package master

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestCompactHeartbeatKeepsMetadataAndDispatchesConfig(t *testing.T) {
	f := newFixture(t)
	machine := f.joined("compact")
	full := protocol.SyncRequest{
		NodeID: machine.NodeID, Version: "current", NginxVersion: "1.28.0", ConfirmOnline: true,
		Capabilities: []string{protocol.CompactHeartbeatCapability, "sse"},
	}
	compact := protocol.SyncRequest{NodeID: machine.NodeID,
		NodeInfoTag: protocol.NodeInfoTag(full.Version, full.NginxVersion, full.Capabilities),
		Metrics:     &protocol.Metrics{Time: time.Now().UTC().Add(-20 * time.Second), Requests: 3},
	}
	f.call("POST", protocol.HeartbeatPath, compact, 401, "", nil)
	var reply protocol.SyncResponse
	f.call("POST", protocol.HeartbeatPath, compact, 200, machine.Token, &reply)
	if !reply.NeedNodeInfo {
		t.Fatal("unregistered metadata should require a full sync")
	}
	var count int
	if err := f.core.db.QueryRow("SELECT count(*) FROM samples WHERE worker=?", machine.NodeID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unregistered heartbeat persisted a sample: %d, %v", count, err)
	}
	reply = protocol.SyncResponse{}
	f.call("POST", protocol.SyncPath, full, 200, machine.Token, &reply)
	if !reply.CompactHeartbeat {
		t.Fatal("full sync did not negotiate compact heartbeats")
	}
	site := f.site(machine.NodeID, "events", 8081)
	site.Routes[0].SSE = true
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	rev := f.publish(machine.NodeID)
	reply = protocol.SyncResponse{}
	f.call("POST", protocol.HeartbeatPath, compact, 200, machine.Token, &reply)
	if reply.Snapshot == nil || reply.Snapshot.Revision != rev || reply.NeedNodeInfo {
		t.Fatalf("compact heartbeat did not receive the published configuration: %+v", reply)
	}
	compact.AppliedRevision, compact.AttemptedRevision, compact.ConfirmOnline = rev, rev, true
	f.call("POST", protocol.HeartbeatPath, compact, 200, machine.Token, nil)
	node, err := load[Node](f.core.db, "node", machine.NodeID)
	if err != nil || node.AppliedRevision != rev || !slices.Equal(node.Capabilities, full.Capabilities) ||
		node.Version != full.Version || node.NginxVersion != full.NginxVersion || nodeStatus(node).Status != "online" {
		t.Fatalf("unexpected machine state after compact heartbeat: %+v, %v", node, err)
	}
	if err := f.core.db.QueryRow("SELECT count(*) FROM samples WHERE worker=?", machine.NodeID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected exactly one stored sample after retry: %d, %v", count, err)
	}
}

func TestFreshMetricIsStoredBeforeLongPollCompletes(t *testing.T) {
	f := newFixture(t)
	machine := f.joined("metrics")
	m := protocol.Metrics{Time: time.Now().UTC().Add(-20 * time.Second), Requests: 3}
	in := protocol.SyncRequest{NodeID: machine.NodeID, Version: "legacy", Metrics: &m}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", protocol.SyncPath, bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+machine.Token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.core.ServeHTTP(httptest.NewRecorder(), req)
	}()
	defer func() { cancel(); <-done }()
	wait, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := waitUntil(wait, 10*time.Millisecond, func() (bool, error) {
		var count int
		err := f.core.db.QueryRow("SELECT count(*) FROM samples WHERE worker=?", machine.NodeID).Scan(&count)
		return count == 1, err
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("recent metric triggered an extra heartbeat")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	<-done
	m.Time = time.Now().UTC().Add(-2 * time.Minute)
	var reply protocol.SyncResponse
	start := time.Now()
	f.call("POST", protocol.SyncPath, in, 200, machine.Token, &reply)
	if time.Since(start) > 3*time.Second || reply.CompactHeartbeat {
		t.Fatal("backlog should drain promptly using the legacy protocol")
	}
}
