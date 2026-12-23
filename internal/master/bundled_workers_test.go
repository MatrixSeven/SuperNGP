package master

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestBundledWorkers(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sums := ""
	for _, arch := range []string{"amd64", "arm64"} {
		name := workerArtifactName("linux", arch)
		path := filepath.Join(bin, name)
		cmd := exec.Command("go", "build", "-ldflags=-s -w -X main.version=v2.0.10", "-o", path, "../../cmd/worker")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v: %s", name, err, out)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sums += fmt.Sprintf("%x  %s\n", sha256.Sum256(body), name)
	}
	write("VERSION", "v2.0.10\n")
	write("SHA256SUMS", sums)
	f := fixtureAt(t, dir)
	node := f.joined("existing")
	_, token := f.node("new")
	var catalog []protocol.Release
	f.call("GET", "/api/releases", nil, 200, "", &catalog)
	if len(catalog) != 2 || catalog[0].Arch != "amd64" || catalog[1].Arch != "arm64" {
		t.Fatal(catalog)
	}
	for _, rel := range catalog {
		if rel.OS != "linux" || rel.Version != "v2.0.10" || rel.Verify(node.ReleasePublicKey) != nil {
			t.Fatal(rel)
		}
		body := f.call("GET", "/api/bootstrap/linux/"+rel.Arch, nil, 200, token, nil)
		if fmt.Sprintf("%x", sha256.Sum256(body)) != rel.SHA256 {
			t.Fatal("bootstrap package mismatch", rel)
		}
	}
	f.call("POST", "/api/nodes/"+node.NodeID+"/update", map[string]string{"release_id": catalog[0].ID}, 200, "", nil)

	for _, version := range []string{"2.0.10", "v2.0.10-rc.1", "v2.0.9"} {
		write("VERSION", version)
		if err := f.core.importBundledWorkers(); err != nil {
			t.Fatal(err)
		}
	}
	var rows []protocol.Release
	f.call("GET", "/api/releases", nil, 200, "", &rows)
	if !slices.Equal(rows, catalog) {
		t.Fatalf("restart or rollback changed releases: %v", rows)
	}

	write("VERSION", "v2.1.0-rc.1")
	write("SHA256SUMS", strings.Repeat("0", 64)+sums[64:])
	if err := f.core.importBundledWorkers(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum rejection, got %v", err)
	}
}
