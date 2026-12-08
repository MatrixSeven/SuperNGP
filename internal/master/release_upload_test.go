package master

import (
	"bytes"
	"debug/buildinfo"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestSameVersionUpgradeLeavesExistingAssignmentUntouched(t *testing.T) {
	f := newFixture(t)
	machine := f.joined("current")
	node, err := load[Node](f.core.db, "node", machine.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	node.Version = "v1.5.2"
	node.ReleaseID, node.ExpectedVersion, node.UpgradeAttempt, node.UpgradeStatus = "other", "v1.5.3", "attempt", "pending"
	if err := put(f.core.db, "node", node.ID, node); err != nil {
		t.Fatal(err)
	}
	rel := protocol.Release{ID: id(), Version: "1.5.2", OS: node.OS, Arch: node.Arch}
	if err := put(f.core.db, "release", rel.ID, rel); err != nil {
		t.Fatal(err)
	}
	f.call("POST", "/api/nodes/"+node.ID+"/update", map[string]string{"release_id": rel.ID}, http.StatusConflict, "", nil)
	after, err := load[Node](f.core.db, "node", node.ID)
	if err != nil || after.UpgradeAttempt != node.UpgradeAttempt || after.UpgradeStatus != node.UpgradeStatus ||
		after.ReleaseID != node.ReleaseID || after.ExpectedVersion != node.ExpectedVersion {
		t.Fatalf("existing upgrade changed: %+v, %v", after, err)
	}
}

func TestUploadReleaseInfersPlatformAndRejectsVersionAlias(t *testing.T) {
	f := newFixture(t)
	filename := filepath.Join(t.TempDir(), "worker.exe")
	cmd := exec.Command("go", "build", "-o", filename, "../../cmd/worker")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=windows", "GOARCH=arm64")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build Worker: %v: %s", err, output)
	}
	if _, err := buildinfo.ReadFile(filename); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(version, platform string, expected int) {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField("version", version); err != nil {
			t.Fatal(err)
		}
		if platform != "" {
			if err := writer.WriteField("os", platform); err != nil {
				t.Fatal(err)
			}
		}
		file, err := writer.CreateFormFile("file", "worker.exe")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(binary); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest("POST", f.server.URL+"/api/releases", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())
		resp, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		result, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != expected {
			t.Fatalf("upload HTTP %d, want %d: %s (%v)", resp.StatusCode, expected, result, err)
		}
	}
	upload("v1.5.2", "linux", 400)
	upload("v1.5.2", "", 200)
	upload("1.5.2", "", 409)
	var releases []protocol.Release
	f.call("GET", "/api/releases", nil, 200, "", &releases)
	if len(releases) != 1 || releases[0].OS != "windows" || releases[0].Arch != "arm64" ||
		releases[0].Version != "v1.5.2" || strings.TrimSpace(releases[0].Signature) == "" {
		t.Fatalf("incorrect upload metadata: %+v", releases)
	}
}
