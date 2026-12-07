package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type upgradeState struct {
	Active, Previous, Pending string
	Attempt                   string
	Release                   *protocol.Release
	Result                    *protocol.UpgradeResult
}

func loadUpgrade(dir string, s *upgradeState) error {
	*s = upgradeState{}
	err := readJSON(filepath.Join(dir, "upgrade.json"), s)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func saveUpgrade(dir string, s upgradeState) error {
	return writeJSON(filepath.Join(dir, "upgrade.json"), s)
}
func upgradeBinary(dir, digest string) (string, error) {
	if digest == "" {
		return os.Executable()
	}
	b, e := hex.DecodeString(digest)
	if e != nil || len(b) != sha256.Size {
		return "", errors.New("invalid binary digest")
	}
	name := digest
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, "versions", name), nil
}

const releaseReadIdle = 45 * time.Second

type releaseReader struct {
	io.Reader
	idle *time.Timer
}

func (r releaseReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.idle.Reset(releaseReadIdle)
	}
	return n, err
}

type upgradeDownload struct {
	release protocol.Release
	attempt string
	cancel  context.CancelFunc
	done    chan error
}

func startUpgradeDownload(ctx context.Context, dir string, api *api, release protocol.Release, attempt string) *upgradeDownload {
	ctx, cancel := context.WithCancel(ctx)
	d := &upgradeDownload{release: release, attempt: attempt, cancel: cancel, done: make(chan error, 1)}
	go func() {
		d.done <- downloadUpgrade(ctx, dir, api, release)
	}()
	return d
}

func downloadUpgrade(ctx context.Context, dir string, api *api, r protocol.Release) error {
	if err := r.Verify(api.id.ReleasePublicKey); err != nil {
		return err
	}
	if r.OS != runtime.GOOS || r.Arch != runtime.GOARCH || !identifier.MatchString(r.ID) || r.Version == "" || r.Size <= 0 || r.Size > 128<<20 {
		return errors.New("signed release has invalid platform, ID or size")
	}
	path, err := upgradeBinary(dir, r.SHA256)
	if err != nil || r.SHA256 == "" {
		return errors.New("invalid signed digest")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	requestCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(releaseReadIdle, func() {
		cancel(errors.New("升级包下载连续 45 秒没有收到数据"))
	})
	defer idle.Stop()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, api.id.Master+protocol.ReleasePath+r.ID, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+api.id.Token)
	dl := &http.Client{Timeout: 2 * time.Hour, CheckRedirect: noRedirect, Transport: api.client.Transport}
	res, err := dl.Do(req)
	if err != nil {
		if cause := context.Cause(requestCtx); cause != nil {
			return cause
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("release download HTTP %d", res.StatusCode)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".release-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	reader := releaseReader{Reader: res.Body, idle: idle}
	n, err := io.Copy(io.MultiWriter(h, f), io.LimitReader(reader, r.Size+1))
	idle.Stop()
	if err != nil && requestCtx.Err() != nil {
		err = context.Cause(requestCtx)
	}
	if err == nil && (n != r.Size || hex.EncodeToString(h.Sum(nil)) != r.SHA256) {
		err = errors.New("release size or SHA256 mismatch")
	}
	if err == nil {
		err = f.Chmod(0700)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	testCtx, stopVersionCheck := context.WithTimeout(ctx, 8*time.Second)
	defer stopVersionCheck()
	out, err := exec.CommandContext(testCtx, path, "version").Output()
	if err != nil {
		return fmt.Errorf("release version check: %w", err)
	}
	if strings.TrimSpace(string(out)) != r.Version {
		return errors.New("release binary version differs from signed version")
	}
	return nil
}

func stageUpgrade(dir string, state upgradeState, r protocol.Release, attempt string) error {
	if state.Active == r.SHA256 {
		return errors.New("worker already runs this release binary")
	}
	state.Attempt = attempt
	state.Pending = r.SHA256
	state.Release = &r
	state.Result = &protocol.UpgradeResult{ReleaseID: r.ID, Attempt: attempt, Status: "staged"}
	return saveUpgrade(dir, state)
}
func confirmUpgrade(dir, version string) error {
	var s upgradeState
	if err := loadUpgrade(dir, &s); err != nil {
		return err
	}
	if s.Pending == "" || s.Release == nil || s.Release.Version != version {
		return errors.New("pending version differs from running agent")
	}
	s.Previous = s.Active
	s.Active = s.Pending
	s.Pending = ""
	s.Result = &protocol.UpgradeResult{ReleaseID: s.Release.ID, Attempt: s.Attempt, Status: "applied"}
	return saveUpgrade(dir, s)
}
func fallback(dir string, s upgradeState, cause string) error {
	if s.Release == nil {
		return errors.New("missing signed release metadata for fallback")
	}
	if s.Pending == "" {
		s.Active = s.Previous
		s.Previous = ""
	}
	s.Pending = ""
	s.Result = &protocol.UpgradeResult{ReleaseID: s.Release.ID, Attempt: s.Attempt, Status: "failed", Error: cause}
	return saveUpgrade(dir, s)
}

const UpgradeExit = 75

// The original launcher remains unchanged and therefore runnable on both Linux
// and Windows. The SCM/systemd service always starts this launcher after reboot.
func Supervise(ctx context.Context, dir string) error {
	var err error
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	lock, err := acquire(dir, "supervisor.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	for ctx.Err() == nil {
		var state upgradeState
		if err = loadUpgrade(dir, &state); err != nil {
			return err
		}
		digest := state.Active
		if state.Pending != "" {
			digest = state.Pending
		}
		executable, err := upgradeBinary(dir, digest)
		if err != nil {
			return err
		}
		cmd := exec.Command(executable, "agent", "--data-dir", dir)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			if digest == "" {
				return err
			}
			if err = fallback(dir, state, "start: "+err.Error()); err != nil {
				return err
			}
			continue
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		var watchdog <-chan time.Time
		var timer *time.Timer
		if state.Pending != "" {
			timer = time.NewTimer(30 * time.Second)
			watchdog = timer.C
		}
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			<-done
			if timer != nil {
				timer.Stop()
			}
			return nil
		case <-watchdog:
			var now upgradeState
			if err := loadUpgrade(dir, &now); err != nil {
				_ = cmd.Process.Kill()
				<-done
				return err
			}
			if now.Pending != "" {
				_ = cmd.Process.Kill()
				<-done
				if err := fallback(dir, now, "new worker failed to confirm local startup within 30s"); err != nil {
					return err
				}
				continue
			}
			select {
			case err = <-done:
			case <-ctx.Done():
				_ = cmd.Process.Kill()
				<-done
				return nil
			}
		case err = <-done:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == UpgradeExit {
			continue
		}
		if digest == "" {
			return err
		}
		if e := loadUpgrade(dir, &state); e != nil {
			return e
		}
		if err == nil {
			err = errors.New("new worker stopped unexpectedly")
		}
		if e := fallback(dir, state, err.Error()); e != nil {
			return e
		}
	}
	return nil
}
