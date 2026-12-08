//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"super-ngp/internal/worker"
	"time"
)

const serviceName = "SuperNGPWorker"

type handler struct{ dir string }

func (h handler) Execute(_ []string, events <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- worker.Supervise(ctx, h.dir) }()
	live := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- live
	for {
		select {
		case e := <-events:
			switch e.Cmd {
			case svc.Interrogate:
				status <- live
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		case err := <-done:
			if err != nil {
				return true, 1
			}
			return false, 0
		}
	}
}
func runService(_ context.Context, dir string) error { return svc.Run(serviceName, handler{dir}) }
func serviceHelp() string {
	return "请用 Get-Service SuperNGPWorker 检查服务状态，并核对 Master 地址和 Worker 日志；自定义 nginx.exe 与日志目录需允许 NT SERVICE\\SuperNGPWorker 读取、写入对应文件"
}

func servicePID(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m, err := mgr.Connect()
	if err != nil {
		return 0, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return 0, err
	}
	if st.State != svc.Running || st.ProcessId == 0 {
		return 0, fmt.Errorf("SCM 服务状态 %d，Win32 退出码 %d", st.State, st.Win32ExitCode)
	}
	return int(st.ProcessId), nil
}

func sameWindowsService(config mgr.Config, exe, dir string) bool {
	args, err := windows.DecomposeCommandLine(config.BinaryPathName)
	return err == nil && len(args) == 4 && strings.EqualFold(filepath.Clean(args[0]), filepath.Clean(exe)) && args[1] == "service" && args[2] == "--data-dir" && strings.EqualFold(filepath.Clean(args[3]), filepath.Clean(dir)) && config.StartType == mgr.StartAutomatic && strings.EqualFold(config.ServiceStartName, `NT AUTHORITY\LocalService`) && config.SidType == windows.SERVICE_SID_TYPE_UNRESTRICTED
}

func stopInstalledService(ctx context.Context, dir, launcher string) (func() error, error) {
	if err := updateInstalledService(ctx, dir, launcher, false); err != nil {
		return nil, err
	}
	return func() error { return updateInstalledService(ctx, dir, launcher, true) }, nil
}

func updateInstalledService(ctx context.Context, dir, launcher string, remove bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	defer s.Close()
	config, err := s.Config()
	if err != nil {
		return err
	}
	if !sameWindowsService(config, launcher, dir) {
		return errors.New("Windows 服务与指定接入程序或目录不匹配")
	}
	st, err := s.Query()
	if err != nil {
		return err
	}
	if remove {
		if st.State != svc.Stopped {
			return errors.New("Windows 接入服务仍在运行")
		}
		return s.Delete()
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return err
		}
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-wait.Done():
			return fmt.Errorf("等待 Windows 接入服务停止: %w", wait.Err())
		case <-ticker.C:
			st, err := s.Query()
			if err != nil || st.State == svc.Stopped {
				return err
			}
		}
	}
}

func removeLauncher(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
		return err
	}
	fmt.Println("正在执行的 Windows 程序文件将在下次开机时删除。")
	return nil
}

func installService(ctx context.Context, dir string) error {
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
	mgrConn, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer mgrConn.Disconnect()
	cfg := mgr.Config{DisplayName: "Super NGP Worker", Description: "Manages one isolated Nginx instance", StartType: mgr.StartAutomatic, ServiceStartName: `NT AUTHORITY\LocalService`, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED}
	service, err := mgrConn.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		service, err = mgrConn.CreateService(serviceName, exe, cfg, "service", "--data-dir", dir)
	}
	if err != nil {
		return fmt.Errorf("打开或创建 Windows 服务失败，请用管理员 PowerShell 执行：%w", err)
	}
	defer service.Close()
	existing, err := service.Config()
	if err != nil {
		return err
	}
	if !sameWindowsService(existing, exe, dir) {
		return fmt.Errorf("existing Windows service %s uses a different executable, data directory or service account", serviceName)
	}
	// Only this service SID gets access to the private prefix. The launcher runs
	// as LocalService, even when an administrator installed it from a user folder.
	sid, _, _, err := windows.LookupSID("", `NT SERVICE\`+serviceName)
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	for _, grant := range []struct{ path, rights string }{{dir, "(OI)(CI)M"}, {exe, "RX"}} {
		cmd := exec.CommandContext(ctx, filepath.Join(system, "icacls.exe"), grant.path, "/grant:r", "*"+sid.String()+":"+grant.rights)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("grant worker service access: %w: %s", err, out)
		}
	}
	if err = service.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 3 * time.Second}}, 86400); err != nil {
		return err
	}
	if err = service.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	st, err := service.Query()
	if err != nil {
		return err
	}
	switch st.State {
	case svc.Running, svc.StartPending:
		return nil
	case svc.Stopped:
		if err = service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return nil
	default:
		return fmt.Errorf("Windows service %s is in state %d; retry after it finishes stopping", serviceName, st.State)
	}
}
