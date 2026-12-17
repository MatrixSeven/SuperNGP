package worker

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"super-ngp/internal/protocol"
)

// An upgrade never writes the system binary. Only completed, verified
// downloads are renamed into this directory.
func nginxReleaseID(path string) string {
	name := filepath.Base(path)
	if name == "nginx" {
		name = filepath.Base(filepath.Dir(path))
	}
	digest, ok := strings.CutPrefix(name, "nginx-")
	if !ok || len(digest) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return ""
	}
	return name
}

func nginxInstallPath(dir, releaseID string) (string, error) {
	if nginxReleaseID(releaseID) != releaseID || releaseID == "" {
		return "", errors.New("无效的 Nginx 版本标识")
	}
	return filepath.Abs(filepath.Join(dir, "runtime", "nginx-versions", releaseID))
}

func (a *api) downloadNginx(ctx context.Context, rel protocol.Release, path string) error {
	if err := rel.Verify(a.id.ReleasePublicKey); err != nil {
		return err
	}
	if runtime.GOOS != "linux" || rel.OS != runtime.GOOS || rel.Arch != runtime.GOARCH ||
		rel.ID != "nginx-"+rel.SHA256 || rel.Version == "" || rel.Size <= 0 || rel.Size > maxNginxPackage {
		return errors.New("Nginx 包签名信息与机器平台或文件不匹配")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if strings.HasPrefix(rel.Version, "openresty-") {
		archive := path + ".zip"
		defer os.Remove(archive)
		if _, _, err := fetchRelease(ctx, a, rel, archive, nil); err != nil {
			return err
		}
		return unpackOpenResty(archive, path)
	}
	_, _, err := fetchRelease(ctx, a, rel, path, nil)
	return err
}

type nginxUpdate struct {
	attempt, path, version string
	done                   chan error
	cancel                 context.CancelFunc
}

func (u *nginxUpdate) close() {
	if u != nil && u.cancel != nil {
		u.cancel()
	}
}

// Keep heartbeats and applied-config reporting live during slow downloads.
// Announce "switching" before taking the main loop through the local switch.
func (u *nginxUpdate) advance(ctx context.Context, a *api, dir string, id *identity, r *Runtime, task *protocol.NginxUpgrade, snap *protocol.Snapshot) (*Runtime, *protocol.UpgradeResult) {
	result := &protocol.UpgradeResult{Attempt: task.Attempt, Status: "switching"}
	fail := func(err error) (*Runtime, *protocol.UpgradeResult) {
		result.Status, result.Error = "failed", err.Error()
		r.note("error", "Nginx: "+result.Error)
		return r, result
	}
	if u.attempt == "" {
		u.attempt = task.Attempt
		if task.Rollback {
			if id.PreviousNginx == "" || id.PreviousNginxVersion != task.Version {
				return fail(errors.New("本地没有对应的上一版 Nginx"))
			}
			u.path = id.PreviousNginx
			return r, result
		}
		rel := task.Release
		if rel == nil || rel.ID != task.ReleaseID || rel.Version != task.Version || task.Attempt == "" {
			return fail(errors.New("无效的 Nginx 升级任务"))
		}
		path, err := nginxInstallPath(dir, rel.ID)
		if err != nil {
			return fail(err)
		}
		if rel.ID == nginxReleaseID(r.Binary) {
			return fail(errors.New("已运行此 Nginx 包"))
		}
		u.path, u.version = path, rel.Version
		if strings.HasPrefix(u.version, "openresty-") {
			u.path = filepath.Join(path, "nginx")
		}
		download, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		u.cancel, u.done = cancel, done
		go func() { done <- a.downloadNginx(download, *rel, path) }()
	}
	if u.done != nil {
		select {
		case err := <-u.done:
			u.done = nil
			u.close()
			if err != nil {
				return fail(fmt.Errorf("Nginx 下载或校验失败：%w", err))
			}
		default:
			result.Status = protocol.UpgradeDownloading
		}
		return r, result
	}
	// Commit the attempt in the same identity write as the new executable,
	// so a restart before the receipt cannot toggle a rollback twice.
	updated := *id
	updated.NginxAttempt = u.attempt
	next, err := r.switchNginx(dir, &updated, u.path, u.version, snap)
	if err != nil {
		if u.version != "" && u.path != id.PreviousNginx {
			removeNginxPackage(dir, u.path)
		}
		return fail(err)
	}
	old := id.PreviousNginx
	*id = updated
	if old != id.Nginx && old != id.PreviousNginx {
		removeNginxPackage(dir, old)
	}
	result.Status = "applied"
	next.note("info", "Nginx 已切换至 "+next.Version)
	return next, result
}
