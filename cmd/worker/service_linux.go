//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"super-ngp/internal/worker"
)

func runService(ctx context.Context, d string) error { return worker.Supervise(ctx, d) }
func unitArg(s string) (string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("invalid systemd argument")
	}
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%", "$", "$$").Replace(s) + "\"", nil
}
func installService(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.json")); err != nil {
		return fmt.Errorf("first enroll with join --register-only: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root := os.Geteuid() == 0
	units := "/etc/systemd/system"
	target := "multi-user.target"
	args := []string{}
	if !root {
		conf, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		units = filepath.Join(conf, "systemd", "user")
		target = "default.target"
		args = []string{"--user"}
	}
	if err := os.MkdirAll(units, 0755); err != nil {
		return err
	}
	exe, err = unitArg(exe)
	if err != nil {
		return err
	}
	dir, err = unitArg(dir)
	if err != nil {
		return err
	}
	name := "super-ngp-worker.service"
	// The supervisor stops its Go agent. Only stop-nginx owns the data-plane shutdown.
	body := fmt.Sprintf("[Unit]\nDescription=Super NGP Worker\nAfter=network.target\n\n[Service]\nExecStart=%s run --data-dir %s\nRestart=on-failure\nRestartSec=3\nKillMode=process\nUMask=0077\n\n[Install]\nWantedBy=%s\n", exe, dir, target)
	path := filepath.Join(units, name)
	if b, e := os.ReadFile(path); e == nil && string(b) != body {
		return fmt.Errorf("existing service %s uses different settings", path)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		return err
	}
	for _, cmd := range [][]string{{"daemon-reload"}, {"enable", "--now", name}} {
		out, err := exec.Command("systemctl", append(args, cmd...)...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl: %s: %w", out, err)
		}
	}
	if !root {
		fmt.Println("Installed a per-user systemd service. Boot before login requires lingering for this user.")
	}
	return nil
}
