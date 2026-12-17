package worker

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
	"super-ngp/internal/releasepatch"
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

type upgradeDownloadResult struct {
	transfer *protocol.ReleaseTransfer
	err      error
}

type upgradeDownload struct {
	release protocol.Release
	attempt string
	cancel  context.CancelFunc
	done    chan upgradeDownloadResult
}

func startUpgradeDownload(ctx context.Context, dir string, api *api, release protocol.Release, attempt string) *upgradeDownload {
	ctx, cancel := context.WithCancel(ctx)
	d := &upgradeDownload{release: release, attempt: attempt, cancel: cancel, done: make(chan upgradeDownloadResult, 1)}
	go func() {
		transfer, err := downloadUpgrade(ctx, dir, api, release)
		d.done <- upgradeDownloadResult{transfer: transfer, err: err}
	}()
	return d
}

func downloadUpgrade(ctx context.Context, dir string, api *api, r protocol.Release) (*protocol.ReleaseTransfer, error) {
	if err := r.Verify(api.id.ReleasePublicKey); err != nil {
		return nil, err
	}
	if r.OS != runtime.GOOS || r.Arch != runtime.GOARCH || !identifier.MatchString(r.ID) || strings.HasPrefix(r.ID, "nginx-") || r.Version == "" || r.Size <= 0 || r.Size > 128<<20 {
		return nil, errors.New("signed release has invalid platform, ID or size")
	}
	path, err := upgradeBinary(dir, r.SHA256)
	if err != nil || r.SHA256 == "" {
		return nil, errors.New("invalid signed digest")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	var base []byte
	if current, err := os.Executable(); err == nil && r.Size <= releasepatch.MaxBinary {
		base, _ = releasepatch.ReadBinary(current)
	}
	transfer, err := downloadReleaseFile(ctx, api, r, path, base)
	if err != nil {
		return transfer, err
	}
	testCtx, stopVersionCheck := context.WithTimeout(ctx, 8*time.Second)
	defer stopVersionCheck()
	out, err := exec.CommandContext(testCtx, path, "version").Output()
	if err != nil {
		return transfer, fmt.Errorf("release version check: %w", err)
	}
	if strings.TrimSpace(string(out)) != r.Version {
		return transfer, errors.New("release binary version differs from signed version")
	}
	return transfer, nil
}

func downloadReleaseFile(ctx context.Context, api *api, release protocol.Release, path string, base []byte) (*protocol.ReleaseTransfer, error) {
	transfer, delta, err := fetchRelease(ctx, api, release, path, base)
	if err != nil && delta && ctx.Err() == nil {
		// An invalid patch leaves the active agent untouched. Retry once without negotiation.
		transfer, _, err = fetchRelease(ctx, api, release, path, nil)
		if transfer != nil {
			transfer.Fallback = true
		}
	}
	return transfer, err
}

func fetchRelease(ctx context.Context, api *api, r protocol.Release, path string, base []byte) (*protocol.ReleaseTransfer, bool, error) {
	requestCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(releaseReadIdle, func() {
		cancel(errors.New("升级包下载连续 45 秒没有收到数据"))
	})
	defer idle.Stop()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, api.id.Master+protocol.ReleasePath+r.ID, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+api.id.Token)
	var baseHash string
	if len(base) != 0 {
		baseHash = releasepatch.SHA256(base)
		req.Header.Set(protocol.ReleaseBaseHeader, baseHash)
	}
	dl := &http.Client{Timeout: 2 * time.Hour, CheckRedirect: noRedirect, Transport: api.client.Transport}
	res, err := dl.Do(req)
	if err != nil {
		if cause := context.Cause(requestCtx); cause != nil {
			return nil, false, cause
		}
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("release download HTTP %d", res.StatusCode)
	}
	metadata := res.Header.Get(protocol.ReleaseDeltaHeader)
	isDelta := metadata != ""
	f, err := os.CreateTemp(filepath.Dir(path), ".release-*")
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(f.Name())
	transfer := &protocol.ReleaseTransfer{Mode: "full", FullBytes: r.Size}
	reader := releaseReader{Reader: res.Body, idle: idle}
	if isDelta {
		transfer.Mode = "delta"
		transfer.DeltaBytes, err = unpackReleaseDelta(f, reader, base, baseHash, metadata, r, api.id.ReleasePublicKey)
	} else {
		h := sha256.New()
		var n int64
		n, err = io.Copy(io.MultiWriter(h, f), io.LimitReader(reader, r.Size+1))
		if err == nil && (n != r.Size || hex.EncodeToString(h.Sum(nil)) != r.SHA256) {
			err = errors.New("release size or SHA256 mismatch")
		}
	}
	idle.Stop()
	if err != nil && requestCtx.Err() != nil {
		err = context.Cause(requestCtx)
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
		return nil, isDelta, err
	}
	if err := ctx.Err(); err != nil {
		return nil, isDelta, err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return nil, false, err
	}
	syncDir(filepath.Dir(path))
	return transfer, isDelta, nil
}

func unpackReleaseDelta(dest io.Writer, reader releaseReader, base []byte, baseHash, encoded string, release protocol.Release, key string) (int64, error) {
	if baseHash == "" || len(encoded) > 2048 {
		return 0, errors.New("unexpected release delta")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	var delta protocol.ReleaseDelta
	if err != nil || json.Unmarshal(data, &delta) != nil ||
		delta.Format != protocol.ReleaseDeltaFormat || delta.BaseSHA256 != baseHash ||
		delta.TargetSHA256 != release.SHA256 || delta.Size <= 0 || delta.Size >= release.Size ||
		release.Size > releasepatch.MaxBinary {
		return 0, errors.New("invalid release delta metadata")
	}
	if err := delta.Verify(key); err != nil {
		return 0, err
	}
	patch, err := io.ReadAll(io.LimitReader(reader, delta.Size+1))
	if err != nil {
		return 0, err
	}
	reader.idle.Stop()
	if int64(len(patch)) != delta.Size || releasepatch.SHA256(patch) != delta.SHA256 {
		return 0, errors.New("release delta size or SHA256 mismatch")
	}
	full, err := releasepatch.Decode(base, patch, release.Size)
	if err != nil {
		return 0, err
	}
	if int64(len(full)) != release.Size || releasepatch.SHA256(full) != release.SHA256 {
		return 0, errors.New("reconstructed release size or SHA256 mismatch")
	}
	_, err = dest.Write(full)
	return delta.Size, err
}

func stageUpgrade(dir string, state upgradeState, r protocol.Release, attempt string, transfer *protocol.ReleaseTransfer) error {
	if state.Active == r.SHA256 {
		return errors.New("worker already runs this release binary")
	}
	state.Attempt = attempt
	state.Pending = r.SHA256
	state.Release = &r
	state.Result = &protocol.UpgradeResult{ReleaseID: r.ID, Attempt: attempt, Status: "staged", Transfer: transfer}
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
	var transfer *protocol.ReleaseTransfer
	if s.Result != nil {
		transfer = s.Result.Transfer
	}
	s.Result = &protocol.UpgradeResult{ReleaseID: s.Release.ID, Attempt: s.Attempt, Status: "applied", Transfer: transfer}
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
	var transfer *protocol.ReleaseTransfer
	if s.Result != nil {
		transfer = s.Result.Transfer
	}
	s.Result = &protocol.UpgradeResult{ReleaseID: s.Release.ID, Attempt: s.Attempt, Status: "failed", Error: cause, Transfer: transfer}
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
