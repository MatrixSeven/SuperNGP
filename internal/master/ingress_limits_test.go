package master

import (
	"database/sql"
	"testing"

	"super-ngp/internal/protocol"
)

func TestPublishRuntimeCapacityAndIPv6ChallengeDraft(t *testing.T) {
	f := newFixture(t)
	legacy := f.joined("legacy IPv4")
	site := protocol.Site{Name: "large", Enabled: true, HTTPPort: 8084, Domains: []string{"files.test"}, NodeIDs: []string{legacy.NodeID}, MaxBodyMiB: 1025}
	f.call("POST", "/api/services", site, 400, "", nil)
	site.MaxBodyMiB = 1
	f.call("POST", "/api/services", site, 200, "", &site)
	f.publish(legacy.NodeID)
	site.IPv6 = true
	site.MaxBodyMiB = 8
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	f.call("POST", "/api/nodes/"+legacy.NodeID+"/publish", nil, 409, "", nil)
	caps := []string{protocol.BodySizeCapability, protocol.IPv6Capability, protocol.RuntimeLimitsCapability}
	// This legacy Worker still has an outstanding IPv4 revision, so this
	// capability report receives a snapshot immediately.
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: legacy.NodeID, Capabilities: caps}, 200, legacy.Token, nil)
	ch := protocol.Challenge{Domain: "files.test", Token: "valid", KeyAuthorization: "valid.data"}
	if err := transaction(f.core.db, func(tx *sql.Tx) error { return writeChallenge(tx, []string{legacy.NodeID}, ch, true) }); err != nil {
		t.Fatal(err)
	}
	n, err := load[Node](f.core.db, "node", legacy.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := revision(f.core.db, n.ID, n.DesiredRevision)
	if err != nil {
		t.Fatal(err)
	}
	if s.Sites[0].IPv6 || len(s.Challenges) != 1 || !s.Challenges[0].IPv6 {
		t.Fatal("initial challenge did not inherit the draft IPv6 choice independently of the applied site")
	}
	policy := protocol.LogPolicy{Enabled: true, MaxMegabytes: 8, KeepFiles: 3, WorkerProcesses: "auto", WorkerConnections: 63}
	f.call("PUT", "/api/log-policy", policy, 400, "", nil)
	policy.WorkerConnections = 4096
	f.call("PUT", "/api/log-policy", policy, 200, "", nil)
	r := f.publish(n.ID)
	s, err = revision(f.core.db, n.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Sites[0].IPv6 || s.Sites[0].MaxBodyMiB != 8 || s.LogPolicy.WorkerProcesses != "auto" || s.LogPolicy.WorkerConnections != 4096 {
		t.Fatalf("published settings did not match draft: %+v", s)
	}
	old := Node{Name: "old", OS: "linux"}
	for _, snap := range []protocol.Snapshot{
		{LogPolicy: s.LogPolicy},
		{Sites: []protocol.Site{{Enabled: true, IPv6: true}}},
		{Sites: []protocol.Site{{Enabled: true, MaxBodyMiB: 8}}},
		{Challenges: s.Challenges},
	} {
		if err := checkCapabilities(old, snap); err == nil {
			t.Fatalf("old worker accepted unavailable settings: %+v", snap)
		}
	}
}
