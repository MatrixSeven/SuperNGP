//go:build linux

package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"super-ngp/internal/protocol"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestRealSupervisorUpgradesAndRestoresPreviousAgent(t *testing.T) {
	bin := os.Getenv("NGP_TEST_NGINX")
	if bin == "" {
		t.Skip("set NGP_TEST_NGINX to run real Worker binary tests")
	}
	dir := t.TempDir()
	build := func(name, source string) []byte {
		t.Helper()
		exe := filepath.Join(dir, name)
		if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+name, "-o", exe, source).CombinedOutput(); err != nil {
			t.Fatalf("compile: %v: %s", err, out)
		}
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	build("initial", "../../cmd/worker")
	payloads := map[string][]byte{"healthy": build("healthy", "../../cmd/worker")}
	source := filepath.Join(dir, "broken.go")
	if err := os.WriteFile(source, []byte(`package main
import("fmt";"os")
func main(){if len(os.Args)>1 && os.Args[1]=="version"{fmt.Println("broken");return};os.Exit(31)}
`), 0600); err != nil {
		t.Fatal(err)
	}
	payloads["broken"] = build("broken", source)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	stateDir := filepath.Join(dir, "data")
	logsDir := filepath.Join(dir, "local logs")
	var mu sync.Mutex
	next := "healthy"
	seenHealthy, seenFallback := false, false
	downloading := make(chan struct{})
	var downloadOnce sync.Once
	attempt := "attempt-1"
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case protocol.JoinPath:
			json.NewEncoder(w).Encode(protocol.JoinResponse{NodeID: "node", Token: "bearer", ReleasePublicKey: base64.StdEncoding.EncodeToString(pub)})
		case protocol.SyncPath:
			if r.Header.Get("Authorization") != "Bearer bearer" {
				http.Error(w, "auth", 401)
				return
			}
			var in protocol.SyncRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "body", 400)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if in.Version == "initial" && in.Upgrade.Matches("healthy", "attempt-1") && in.Upgrade.Status == protocol.UpgradeDownloading {
				downloadOnce.Do(func() { close(downloading) })
			}
			if in.Version == "healthy" && in.Upgrade != nil && in.Upgrade.ReleaseID == "healthy" && in.Upgrade.Status == "applied" && in.Upgrade.Attempt == "attempt-1" {
				seenHealthy = true
				next = "broken"
				attempt = "attempt-2"
			}
			if in.Version == "healthy" && in.Upgrade != nil && in.Upgrade.ReleaseID == "broken" && in.Upgrade.Status == "failed" && in.Upgrade.Attempt == attempt {
				if attempt == "attempt-2" {
					attempt = "attempt-3"
				} else {
					seenFallback = true
					next = ""
				}
			}
			var out protocol.SyncResponse
			if next != "" && in.Version != next {
				b := payloads[next]
				h := sha256.Sum256(b)
				rel := protocol.Release{ID: next, Version: next, OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))}
				rel.Sign(key)
				out.Release = &rel
				out.UpgradeAttempt = attempt
			}
			json.NewEncoder(w).Encode(out)
		default:
			for ver, b := range payloads {
				if r.URL.Path == protocol.ReleasePath+ver && r.Header.Get("Authorization") == "Bearer bearer" {
					if ver == "healthy" {
						_, _ = w.Write(b[:4096])
						w.(http.Flusher).Flush()
						// Keep the body incomplete until this same agent sends a new heartbeat.
						select {
						case <-downloading:
							b = b[4096:]
						case <-r.Context().Done():
							return
						}
					}
					w.Write(b)
					return
				}
			}
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	if err := Join(context.Background(), LocalOptions{Master: control.URL, Token: "once", Nginx: bin, Version: "initial", DataDir: stateDir, LogsDir: logsDir}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(dir, "initial"), "run", "--data-dir", stateDir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			_ = cmd.Process.Kill()
		}
	})
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		passed := seenHealthy && seenFallback
		mu.Unlock()
		if passed {
			rt, err := openRuntime(stateDir, bin)
			if err != nil {
				t.Fatal(err)
			}
			if rt.logPath("worker") != filepath.Join(logsDir, "worker.log") {
				t.Fatal("local log directory was lost during upgrade/fallback")
			}
			return
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("launcher exited before fallback: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	var state upgradeState
	_ = loadUpgrade(stateDir, &state)
	t.Fatal(fmt.Sprintf("supervised upgrade/fallback did not finish: %+v", state))
}
