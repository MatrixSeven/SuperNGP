package master

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

func stageTestNginx(t *testing.T, f *fixture, source, name string) string {
	t.Helper()
	dir := filepath.Join(f.core.opts.ArtifactsDir, "nginx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(b))
	if err = os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, name+".sha256"), []byte(sum), 0600); err != nil {
		t.Fatal(err)
	}
	return "nginx-" + sum
}

func TestRealNginxPackageUpgrade(t *testing.T) {
	source, bin := os.Getenv("NGP_TEST_NGINX_UPGRADE"), os.Getenv("NGP_TEST_NGINX")
	if source == "" || bin == "" || runtime.GOOS != "linux" {
		t.Skip("set NGP_TEST_NGINX_UPGRADE and NGP_TEST_NGINX")
	}
	f := newFixture(t)
	rel := stageTestNginx(t, f, source, filepath.Base(source))
	node, token := f.node("real")
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err := worker.Join(ctx, worker.LocalOptions{Master: f.server.URL, Token: token, DataDir: dir, Nginx: bin, BindIP: "127.0.0.1", Version: "test"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- worker.Agent(ctx, dir, "test") }()
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
		if e := worker.StopNginx(dir); e != nil {
			t.Error(e)
		}
	}()
	wait := func(ready func(Node) bool) Node {
		t.Helper()
		var n Node
		err := waitUntil(ctx, 25*time.Millisecond, func() (bool, error) {
			var err error
			n, err = load[Node](f.core.db, "node", node)
			if n.ApplyError != "" {
				t.Fatal(n.ApplyError)
			}
			if n.NginxUpgrade != nil && n.NginxUpgrade.Status == "failed" {
				t.Fatal(n.NginxUpgrade.Error)
			}
			return ready(n), err
		})
		if err != nil {
			t.Fatalf("waiting for Nginx %v: %+v", err, n.NginxUpgrade)
		}
		return n
	}
	initial := wait(func(n Node) bool { return slices.Contains(n.Capabilities, protocol.NginxUpgradeCapability) })
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	f.site(node, "demo", port)
	rev := f.publish(node)
	wait(func(n Node) bool { return n.AppliedRevision == rev })
	run := func(input any) Node {
		t.Helper()
		var result Node
		f.call("POST", "/api/nodes/"+node+"/nginx-update", input, 200, "", &result)
		n := wait(func(n Node) bool {
			return n.NginxUpgrade != nil && n.NginxUpgrade.Attempt == result.NginxUpgrade.Attempt && n.NginxUpgrade.Status == "applied"
		})
		if n.AppliedRevision != rev || n.DesiredRevision != rev {
			t.Fatal("unexpected configuration publication")
		}
		return n
	}
	updated := run(map[string]string{"releaseId": rel})
	if updated.NginxReleaseID != rel || updated.NginxPreviousVersion != initial.NginxVersion || !slices.Contains(updated.Capabilities, protocol.StreamTCP) || !slices.Contains(updated.Capabilities, protocol.StreamUDP) {
		t.Fatal("package, capabilities or previous version missing")
	}
	restored := run(map[string]bool{"rollback": true})
	if restored.NginxVersion != initial.NginxVersion || restored.NginxReleaseID != "" || restored.NginxPreviousVersion != updated.NginxVersion {
		t.Fatal("rollback did not restore original Nginx")
	}
	t.Logf("%s -> %s -> %s, config #%d", initial.NginxVersion, updated.NginxVersion, restored.NginxVersion, rev)
}

func TestNginxPackageAssignment(t *testing.T) {
	f := newFixture(t)
	// A minimal Linux x86-64 ELF header is enough for the catalog. Never executed.
	src := filepath.Join(t.TempDir(), "test.elf")
	header := make([]byte, 64)
	copy(header, "\x7fELF\x02\x01\x01")
	header[16], header[18], header[20], header[52] = 2, 62, 1, 64
	if err := os.WriteFile(src, header, 0600); err != nil {
		t.Fatal(err)
	}
	const file = "nginx-linux-amd64-1.30.10"
	rel := stageTestNginx(t, f, src, file)
	stageTestNginx(t, f, src, "nginx-linux-arm64-1.30.10") // wrong architecture
	var catalog []protocol.Release
	f.call("GET", "/api/nginx/releases", nil, 200, "", &catalog)
	if len(catalog) != 1 || catalog[0].ID != rel || catalog[0].Arch != "amd64" {
		t.Fatalf("invalid package list: %+v", catalog)
	}
	n, other := f.joined("assigned"), f.joined("other")
	path := "/api/nodes/" + n.NodeID + "/nginx-update"
	target := map[string]string{"releaseId": rel}
	f.call("POST", path, target, 409, "", nil)
	req := protocol.SyncRequest{NodeID: n.NodeID, Version: "v1", NginxVersion: "nginx/1.26.3", ConfirmOnline: true,
		Capabilities: []string{protocol.NginxUpgradeCapability, protocol.DockerCapability}}
	f.call("POST", protocol.SyncPath, req, 200, n.Token, nil)
	f.call("POST", path, map[string]bool{"rollback": true}, 409, "", nil)
	f.call("POST", path, target, 200, "", nil)
	f.call("POST", path, target, 409, "", nil)
	var out protocol.SyncResponse
	f.call("POST", protocol.SyncPath, req, 200, n.Token, &out)
	task := out.NginxUpgrade
	if task == nil || task.Release == nil || task.Release.ID != rel || task.Release.Verify(n.ReleasePublicKey) != nil || out.Release != nil {
		t.Fatal("missing or invalid signed Nginx task")
	}
	f.call("GET", protocol.ReleasePath+rel, nil, 403, other.Token, nil)
	f.call("GET", protocol.ReleasePath+rel, nil, 200, n.Token, nil)
	header[63]++
	if err := os.WriteFile(filepath.Join(f.core.opts.ArtifactsDir, "nginx", file), header, 0600); err != nil {
		t.Fatal(err)
	}
	f.call("GET", protocol.ReleasePath+rel, nil, 503, n.Token, nil)
	req.NginxResult = &protocol.UpgradeResult{Attempt: task.Attempt, Status: "applied"}
	f.call("POST", protocol.SyncPath, req, 200, n.Token, nil)
	got, err := load[Node](f.core.db, "node", n.NodeID)
	if err != nil || got.NginxUpgrade == nil || got.NginxUpgrade.Status != "failed" || got.Version != "v1" {
		t.Fatalf("incorrect current version accepted: %v %v", got.NginxUpgrade, err)
	}
	f.call("GET", protocol.ReleasePath+rel, nil, 403, n.Token, nil)
}
