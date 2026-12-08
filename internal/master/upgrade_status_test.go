package master

import (
	"testing"

	"super-ngp/internal/protocol"
)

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
