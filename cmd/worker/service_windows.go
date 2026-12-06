//go:build windows

package main

import (
	"context"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"os/exec"
	"path/filepath"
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
	mgrConn, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer mgrConn.Disconnect()
	cfg := mgr.Config{DisplayName: "Super NGP Worker", Description: "Manages one isolated Nginx instance", StartType: mgr.StartAutomatic, ServiceStartName: `NT AUTHORITY\LocalService`, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED}
	service, err := mgrConn.CreateService(serviceName, exe, cfg, "service", "--data-dir", dir)
	if err != nil {
		return err
	}
	defer service.Close()
	installed := false
	defer func() {
		if !installed {
			_ = service.Delete()
		}
	}()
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
		cmd := exec.Command(filepath.Join(system, "icacls.exe"), grant.path, "/grant", "*"+sid.String()+":"+grant.rights)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("grant worker service access: %w: %s", err, out)
		}
	}
	if err = service.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 3 * time.Second}}, 86400); err != nil {
		return err
	}
	if err = service.Start(); err != nil {
		return err
	}
	installed = true
	return nil
}
