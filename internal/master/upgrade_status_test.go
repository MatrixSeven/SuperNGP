package master

import (
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

func TestDockerWorkerUsesImageUpgrades(t *testing.T) {
	f := newFixture(t)
	machine := f.joined("docker")
	release := protocol.Release{ID: id(), OS: "linux", Arch: "amd64", Version: "v2"}
	if err := put(f.core.db, "release", release.ID, release); err != nil {
		t.Fatal(err)
	}
	path := "/api/nodes/" + machine.NodeID
	target := map[string]string{"release_id": release.ID}
	f.call("POST", path+"/update", target, 200, "", nil)
	report := protocol.SyncRequest{NodeID: machine.NodeID, Version: "v1", ConfirmOnline: true, Capabilities: []string{protocol.DockerCapability}}
	var reply protocol.SyncResponse
	f.call("POST", protocol.SyncPath, report, 200, machine.Token, &reply)
	var node Node
	f.call("GET", path, nil, 200, "", &node)
	if reply.Release != nil || !slices.Contains(node.Capabilities, protocol.DockerCapability) || node.UpgradeStatus != "failed" {
		t.Fatalf("stale binary assignment on Docker node: %+v", node)
	}
	f.call("POST", path+"/update", target, 409, "", nil)
	f.call("GET", protocol.ReleasePath+release.ID, nil, 403, machine.Token, nil)
}

func TestUpgradeAtRunningVersionSettlesWithoutReceipt(t *testing.T) {
	f := newFixture(t)
	machine := f.joined("edge")
	node, err := load[Node](f.core.db, "node", machine.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	release := protocol.Release{ID: id(), OS: node.OS, Arch: node.Arch, Version: "1.5.13"}
	if err := put(f.core.db, "release", release.ID, release); err != nil {
		t.Fatal(err)
	}
	node.ReleaseID, node.ExpectedVersion, node.UpgradeAttempt = release.ID, release.Version, "old-attempt"
	node.Version, node.UpgradeStatus = "v1.5.13", "pending"
	if err := put(f.core.db, "node", node.ID, node); err != nil {
		t.Fatal(err)
	}

	var state Node
	f.call("GET", "/api/nodes/"+node.ID, nil, 200, "", &state)
	if state.UpgradeStatus != "current" {
		t.Fatalf("stale pending task displayed as %q", state.UpgradeStatus)
	}
	report := protocol.SyncRequest{NodeID: node.ID, Version: node.Version, ConfirmOnline: true}
	var reply protocol.SyncResponse
	f.call("POST", protocol.SyncPath, report, 200, machine.Token, &reply)
	saved, err := load[Node](f.core.db, "node", node.ID)
	if err != nil || saved.UpgradeStatus != "current" || reply.Release != nil {
		t.Fatalf("heartbeat did not settle obsolete upgrade: %+v, offered %v, err %v", saved, reply.Release != nil, err)
	}

	// An actual receipt is still processed after reconciliation.
	report.Upgrade = &protocol.UpgradeResult{ReleaseID: release.ID, Attempt: node.UpgradeAttempt, Status: "applied"}
	f.call("POST", protocol.SyncPath, report, 200, machine.Token, nil)
	saved, err = load[Node](f.core.db, "node", node.ID)
	if err != nil || saved.UpgradeStatus != "applied" {
		t.Fatalf("valid receipt ignored: %+v, %v", saved, err)
	}

	node.Version, node.UpgradeStatus = "v1.5.9", "pending"
	if err := put(f.core.db, "node", node.ID, node); err != nil {
		t.Fatal(err)
	}
	report.Version, report.Upgrade = node.Version, nil
	reply = protocol.SyncResponse{}
	f.call("POST", protocol.SyncPath, report, 200, machine.Token, &reply)
	if reply.Release == nil || reply.Release.ID != release.ID {
		t.Fatal("a different target version must still be offered")
	}
}
