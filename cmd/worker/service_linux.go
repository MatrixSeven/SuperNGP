//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"super-ngp/internal/worker"
)

const linuxService = "super-ngp-worker.service"

func runService(ctx context.Context, d string) error { return worker.Supervise(ctx, d) }
func unitArg(s string) (string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("invalid systemd argument")
	}
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%", "$", "$$").Replace(s) + "\"", nil
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	if os.Geteuid() != 0 {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
func serviceHelp() string {
	if os.Geteuid() != 0 {
		return "请查看 systemctl --user status super-ngp-worker 和 journalctl --user -u super-ngp-worker -n 30，并检查 Master 地址及 Worker 日志"
	}
	return "请查看 systemctl status super-ngp-worker 和 journalctl -u super-ngp-worker -n 30，并检查 Master 地址及 Worker 日志"
}
func servicePID(ctx context.Context) (int, error) { return systemdPID(ctx, linuxService) }
func systemdPID(ctx context.Context, name string) (int, error) {
	out, err := systemctl(ctx, "show", name, "-p", "ActiveState", "-p", "MainPID")
	if err != nil {
		return 0, err
	}
	pid := 0
	state := ""
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ActiveState":
			state = value
		case "MainPID":
			pid, _ = strconv.Atoi(value)
		}
	}
	if state != "active" || pid <= 0 {
		return 0, fmt.Errorf("systemd %s 状态 %s，主进程 PID %d", name, state, pid)
	}
	return pid, nil
}
func installService(ctx context.Context, dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return installSystemd(ctx, dir, exe, linuxService)
}

func systemdUnitLocation(name string) (path, target string, err error) {
	if os.Geteuid() == 0 {
		return filepath.Join("/etc/systemd/system", name), "multi-user.target", nil
	}
	conf, err := os.UserConfigDir()
	return filepath.Join(conf, "systemd", "user", name), "default.target", err
}

func stopInstalledService(ctx context.Context, dir, launcher string) (func() error, error) {
	path, _, err := systemdUnitLocation(linuxService)
	if err != nil {
		return nil, err
	}
	source, err := systemctl(ctx, "show", linuxService, "-p", "FragmentPath")
	if err != nil {
		return nil, err
	}
	if source != "FragmentPath="+path {
		return nil, fmt.Errorf("未找到此安装的 systemd 服务文件 %s，请用原服务账户执行", path)
	}
	configured, err := systemctl(ctx, "cat", "--no-pager", linuxService)
	if err != nil {
		return nil, err
	}
	exe, err := unitArg(launcher)
	if err != nil {
		return nil, err
	}
	data, err := unitArg(dir)
	if err != nil {
		return nil, err
	}
	starts := regexp.MustCompile(`(?m)^[ \t]*ExecStart[ \t]*=.*$`).FindAllString(configured, -1)
	if len(starts) != 1 || starts[0] != "ExecStart="+exe+" run --data-dir "+data {
		return nil, errors.New("systemd 服务与指定接入程序或目录不匹配")
	}
	if _, err := systemctl(ctx, "stop", linuxService); err != nil {
		return nil, err
	}
	return func() error {
		if _, err := systemctl(ctx, "disable", linuxService); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		_, err := systemctl(ctx, "daemon-reload")
		return err
	}, nil
}

func removeLauncher(path string) error { return os.Remove(path) }

func installSystemd(ctx context.Context, dir, exe, name string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.json")); err != nil {
		return fmt.Errorf("first enroll with join --register-only: %w", err)
	}
	path, target, err := systemdUnitLocation(name)
	if err != nil {
		return err
	}
	props, err := systemctl(ctx, "show", name, "-p", "FragmentPath", "-p", "DropInPaths")
	if err != nil {
		return fmt.Errorf("systemd 管理器不可用，请使用已运行的 systemd 或 systemd 用户会话：%w", err)
	}
	for _, line := range strings.Split(props, "\n") {
		key, value, _ := strings.Cut(line, "=")
		if key == "FragmentPath" && value != "" && value != path {
			return fmt.Errorf("existing unit uses another file: %s", value)
		}
		if key == "DropInPaths" && value != "" {
			unit, err := systemctl(ctx, "cat", "--no-pager", name)
			if err != nil {
				return err
			}
			if len(regexp.MustCompile(`(?m)^[ \t]*ExecStart[ \t]*=`).FindAllString(unit, -1)) != 1 {
				return fmt.Errorf("existing unit %s overrides ExecStart; verify the configured Worker and data directory", name)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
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
	// The supervisor stops its Go agent. Only stop-nginx owns the data-plane shutdown.
	body := fmt.Sprintf("[Unit]\nDescription=Super NGP Worker\nAfter=network.target\n\n[Service]\nExecStart=%s run --data-dir %s\nRestart=on-failure\nRestartSec=3\nKillMode=process\nUMask=0077\n\n[Install]\nWantedBy=%s\n", exe, dir, target)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if errors.Is(err, os.ErrExist) {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(b) != body {
			return fmt.Errorf("existing service %s uses different settings or a different data directory", path)
		}
	} else if err != nil {
		return err
	} else {
		_, writeErr := f.WriteString(body)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			_ = os.Remove(path)
			return err
		}
	}
	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	source, err := systemctl(ctx, "show", name, "-p", "FragmentPath")
	if err != nil {
		return err
	}
	source = strings.TrimPrefix(source, "FragmentPath=")
	if source != path {
		return fmt.Errorf("systemd 未加载本次服务文件 %s（实际为 %s）", path, source)
	}
	if _, err := systemctl(ctx, "enable", name); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "start", name); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		out, err := exec.CommandContext(ctx, "loginctl", "show-user", strconv.Itoa(os.Geteuid()), "--property=Linger").Output()
		if err != nil || strings.TrimSpace(string(out)) != "Linger=yes" {
			fmt.Fprintf(os.Stderr, "当前使用 systemd 用户服务。登录前开机自启及注销后运行，需要管理员执行 loginctl enable-linger %d。\n", os.Geteuid())
		}
	}
	return nil
}
