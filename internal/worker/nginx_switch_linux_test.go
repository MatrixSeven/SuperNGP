package worker

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func switchFixture(t *testing.T) (*Runtime, string, string, string, *identity) {
	t.Helper()
	r, dir := testRuntime(t)
	source := os.Getenv("NGP_TEST_NGINX_UPGRADE")
	if source == "" {
		if !r.stream.tcp || !r.stream.udp || r.stream.module != "" {
			t.Skip("set NGP_TEST_NGINX_UPGRADE to a Linux Nginx with built-in Stream")
		}
		source = r.Binary
	}
	pkg := filepath.Join(dir, "runtime", "candidate")
	f, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := atomicCopy(pkg, f, 0700); err != nil {
		t.Fatal(err)
	}
	id := &identity{Nginx: r.Binary, NodeID: "machine", Token: "test-token"}
	if err := writeJSON(filepath.Join(dir, "identity.json"), id); err != nil {
		t.Fatal(err)
	}
	candidate, err := openRuntime(dir, pkg)
	if err != nil {
		t.Fatal(err)
	}
	return r, dir, pkg, strings.TrimPrefix(candidate.Version, "nginx/"), id
}

func TestRealNginxSwitchAndRollback(t *testing.T) {
	r, dir, pkg, version, id := switchFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/long" {
			close(started)
			select {
			case <-req.Context().Done():
				return
			case <-release:
			}
		}
		fmt.Fprint(w, "served")
	}))
	defer backend.Close()
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	port := testPort(t)
	s := protocol.Snapshot{Revision: 7, Sites: []protocol.Site{{ID: "app", Enabled: true, HTTPPort: port, Domains: []string{"app.test"}, Routes: []protocol.Route{{Path: "/", Target: backend.URL}}}}}
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	oldPID, err := r.nginxMasterPID()
	if err != nil {
		t.Fatal(err)
	}
	r.autoBan = &protocol.AutoBanPolicy{Mode: "observe"}
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/long", port), nil)
		req.Host = "app.test"
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err == nil {
			defer resp.Body.Close()
			body, readErr := io.ReadAll(resp.Body)
			if readErr != nil || string(body) != "served" {
				err = fmt.Errorf("old response: %q %v", body, readErr)
			}
		}
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request ended early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for original request")
	}
	next, err := r.switchNginx(dir, id, pkg, version, nil)
	if err != nil {
		t.Fatal(err)
	}
	var saved identity
	if err := readJSON(filepath.Join(dir, "identity.json"), &saved); err != nil || saved != *id || saved.Nginx != pkg || saved.PreviousNginx != r.Binary || saved.PreviousNginxVersion != r.Version || next.autoBan != r.autoBan {
		t.Fatalf("switch did not retain identity/runtime state: %v", err)
	}
	if code, body, _ := getSite(t, port, "app.test", "/"); code != 200 || body != "served" {
		t.Fatalf("new response: %d %s", code, body)
	}
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(r.Dir, "drain-"+oldPID+".pid")); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old master did not exit")
		}
	}
	if pid, err := next.nginxMasterPID(); err != nil || pid == oldPID {
		t.Fatalf("unexpected master: %s %v", pid, err)
	}
	s.Revision++
	if err := next.Apply(s); err != nil {
		t.Fatal(err)
	}
	back, err := next.switchNginx(dir, id, id.PreviousNginx, "", nil)
	if err != nil || id.Nginx != r.Binary || id.PreviousNginx != pkg {
		t.Fatalf("rollback failed: %v", err)
	}
	if rev, ok := back.actual(); !ok || rev != s.Revision {
		t.Fatalf("rollback lost the active revision %d", rev)
	}
}

func TestRealNginxSwitchChecksAndRecovery(t *testing.T) {
	r, dir, pkg, version, id := switchFixture(t)
	if _, err := r.switchNginx(dir, id, pkg, "0.1.0", nil); err == nil {
		t.Fatal("accepted wrong version")
	}
	if err := r.Apply(protocol.Snapshot{Revision: 1}); err != nil {
		t.Fatal(err)
	}
	original, err := r.nginxMasterPID()
	if err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(r.Dir, "entry.conf")
	if err := os.WriteFile(entry, []byte("not_a_valid_directive;"), 0600); err != nil {
		t.Fatal(err)
	}
	_, switchErr := r.switchNginx(dir, id, pkg, version, nil)
	if err := r.switchEntry(r.state.Current); err != nil {
		t.Fatal(err)
	}
	if got, err := r.nginxMasterPID(); switchErr == nil || got != original || err != nil {
		t.Fatal("invalid config disturbed the running process")
	}
	// Pass -V and -t with the real Nginx, then fail only on startup.
	if err := os.Rename(pkg, pkg+".real"); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nfor arg; do case $arg in -V|-t) exec %q \"$@\";; esac; done\nexit 1\n", pkg+".real")
	if err := os.WriteFile(pkg, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.switchNginx(dir, id, pkg, version, nil); err == nil || !strings.Contains(err.Error(), "已恢复") {
		t.Fatalf("expected startup failure and restore: %v", err)
	}
	if rev, ok := r.actual(); !ok || rev != 1 || id.Nginx != r.Binary {
		t.Fatal("original runtime was not restored")
	}
	if _, err := r.nginxMasterPID(); err != nil {
		t.Fatal(err)
	}
}

func TestRealNginxSwitchBeforeFirstPublish(t *testing.T) {
	r, dir, pkg, version, id := switchFixture(t)
	next, err := r.switchNginx(dir, id, pkg, version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(next.Dir, "nginx.pid")); !os.IsNotExist(err) {
		t.Fatal("switch started an unconfigured instance")
	}
	if err := next.Apply(protocol.Snapshot{Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := next.nginxMasterPID(); err != nil {
		t.Fatal(err)
	}
}

func TestRealNginxSwitchRejectsIncompatibleStreamModule(t *testing.T) {
	r, dir, pkg, version, id := switchFixture(t)
	if r.stream.module == "" || !r.stream.tcp {
		t.Skip("requires a dynamic Stream module on the original Nginx")
	}
	s := protocol.Stream{ID: "tcp", Protocol: "tcp", ListenIP: "127.0.0.1", Port: testPort(t), Servers: []protocol.UpstreamServer{{Address: "127.0.0.1:12345"}}}
	if err := r.Apply(protocol.Snapshot{Revision: 1, Streams: []protocol.Stream{s}}); err != nil {
		t.Fatal(err)
	}
	pid, err := r.nginxMasterPID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.switchNginx(dir, id, pkg, version, nil); err == nil || !strings.Contains(err.Error(), "Stream") {
		t.Fatalf("expected Stream incompatibility, got %v", err)
	}
	if got, err := r.nginxMasterPID(); err != nil || got != pid {
		t.Fatal("stream conflict disturbed original master")
	}
}
