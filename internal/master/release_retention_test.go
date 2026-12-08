package master

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

func TestReleaseRetentionKeepsTwoVersionsAndFinishesExistingUpgrade(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	dir := filepath.Join(f.core.opts.DataDir, "releases")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	add := func(version, osName, arch string) protocol.Release {
		t.Helper()
		rel := protocol.Release{ID: id(), OS: osName, Arch: arch, Version: version}
		if err := put(f.core.db, "release", rel.ID, rel); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel.ID), []byte(version), 0600); err != nil {
			t.Fatal(err)
		}
		return rel
	}
	started := add("old", "linux", "amd64")
	unused := add("old", "windows", "amd64")
	running := add("v1", "linux", "amd64")
	update := "/api/nodes/" + node.NodeID + "/update"
	f.call("POST", update, map[string]string{"release_id": started.ID}, 200, "", nil)
	second := add("v2", "linux", "amd64")
	latest := add("v3", "linux", "amd64")
	secondLate := add("v2", "windows", "arm64")

	f.core.maintainNodes()
	var rows []protocol.Release
	f.call("GET", "/api/releases", nil, 200, "", &rows)
	if want := []protocol.Release{latest, second, secondLate}; !slices.Equal(rows, want) {
		t.Fatalf("release catalog: got %v, want %v", rows, want)
	}
	f.call("POST", update, map[string]string{"release_id": started.ID}, 409, "", nil)
	f.call("GET", protocol.ReleasePath+started.ID, nil, 200, node.Token, nil)
	for _, rel := range []protocol.Release{started, running, latest, second, secondLate} {
		if _, err := os.Stat(filepath.Join(dir, rel.ID)); err != nil {
			t.Fatalf("required file %s %s: %v", rel.Version, rel.OS, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, unused.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused file survived maintenance: %v", err)
	}

	if err := os.MkdirAll(f.core.opts.ArtifactsDir, 0700); err != nil {
		t.Fatal(err)
	}
	bundled := filepath.Join(f.core.opts.ArtifactsDir, "worker-linux-amd64")
	if err := os.WriteFile(bundled, []byte("bundled"), 0600); err != nil {
		t.Fatal(err)
	}
	_, joinToken := f.node("new-edge")
	body := f.call("GET", "/api/bootstrap/linux/amd64", nil, 200, joinToken, nil)
	if string(body) != latest.Version {
		t.Fatalf("bootstrap selected %q, want %q", body, latest.Version)
	}

	var state Node
	f.call("POST", update, map[string]string{"release_id": latest.ID}, 200, "", &state)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{
		NodeID: node.NodeID, Version: latest.Version, ConfirmOnline: true,
		Upgrade: &protocol.UpgradeResult{ReleaseID: latest.ID, Attempt: state.UpgradeAttempt, Status: "applied"},
	}, 200, node.Token, nil)
	f.core.maintainNodes()
	for _, rel := range []protocol.Release{started, running} {
		if _, err := os.Stat(filepath.Join(dir, rel.ID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("obsolete file for %s survived the completed upgrade: %v", rel.Version, err)
		}
	}
}
