//go:build linux

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

func TestRealSystemdInstallationWaitAndRetry(t *testing.T) {
	bin := os.Getenv("NGP_TEST_NGINX")
	if os.Getenv("NGP_TEST_SYSTEMD") != "1" || bin == "" || os.Geteuid() == 0 {
		t.Skip("requires opted-in systemd user manager and NGP_TEST_NGINX")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	tmp := t.TempDir()
	name := fmt.Sprintf("ngp-install-test-%d-%d.service", os.Getpid(), time.Now().UnixNano())
	exe, dir := filepath.Join(tmp, "worker"), filepath.Join(tmp, "data")
	if out, e := exec.CommandContext(ctx, "go", "build", "-o", exe, ".").CombinedOutput(); e != nil {
		t.Fatalf("build: %v %s", e, out)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var reject atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case protocol.JoinPath:
			json.NewEncoder(w).Encode(protocol.JoinResponse{NodeID: "node", Token: "valid-bearer", ReleasePublicKey: base64.StdEncoding.EncodeToString(pub)})
		case protocol.SyncPath:
			if r.Header.Get("Authorization") != "Bearer valid-bearer" || reject.Load() {
				http.Error(w, "failed", 401)
				return
			}
			json.NewEncoder(w).Encode(protocol.SyncResponse{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// The ephemeral service uses the test fixture's Nginx shared libraries.
	wrapper := filepath.Join(tmp, "nginx")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexport LD_LIBRARY_PATH="+quote(os.Getenv("LD_LIBRARY_PATH"))+"\nexec "+quote(bin)+" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, exe, "join", "--master", srv.URL, "--token", "one-time", "--data-dir", dir, "--nginx", wrapper, "--register-only").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "正在验证 Nginx") {
		t.Fatalf("registration stage: %s %v", out, err)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = systemctl(c, "disable", "--now", name)
		_ = os.Remove(filepath.Join(config, "systemd", "user", name))
		_, _ = systemctl(c, "daemon-reload")
	})
	wait := func(timeout time.Duration) error {
		challenge, err := worker.BeginOnlineCheck(dir)
		if err != nil {
			return err
		}
		defer challenge.Close()
		if err := installSystemd(ctx, dir, exe, name); err != nil {
			return err
		}
		c, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return challenge.Wait(c, func(ctx context.Context) (int, error) { return systemdPID(ctx, name) })
	}
	if err := wait(8 * time.Second); err != nil {
		t.Fatal(err)
	}
	pid, err := systemdPID(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := wait(8 * time.Second); err != nil {
		t.Fatal(err)
	}
	again, _ := systemdPID(ctx, name)
	if pid != again {
		t.Fatal("idempotent install restarted a healthy service")
	}
	reject.Store(true)
	if err := wait(4 * time.Second); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("rejected sync returned %v", err)
	}
	reject.Store(false)
	if err := wait(8 * time.Second); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(tmp, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "identity.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := installSystemd(ctx, other, exe, name); err == nil {
		t.Fatal("overwrote differently configured service")
	}
	alive, _ := systemdPID(ctx, name)
	if alive != pid {
		t.Fatal("different-directory retry changed PID " + strconv.Itoa(pid))
	}
}
