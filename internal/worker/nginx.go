package worker

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The managed prefix supplies configuration, logs, keys and temporary paths
// independently of how the host's Nginx executable is provisioned.
func resolveNginx(dataDir, explicit string) (string, error) {
	return selectNginx(context.Background(), LocalOptions{DataDir: dataDir, Nginx: explicit})
}

func selectNginx(ctx context.Context, opts LocalOptions) (string, error) {
	dataDir, explicit, progress := opts.DataDir, opts.Nginx, opts.Progress
	if explicit != "" {
		p, err := exec.LookPath(explicit)
		if err != nil {
			return "", err
		}
		return filepath.Abs(p)
	}
	name := "nginx"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dest, err := filepath.Abs(filepath.Join(dataDir, "runtime", name))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dest); err == nil {
		if progress != nil {
			progress("复用 Worker 数据目录中的 Nginx。")
		}
		return dest, nil
	}
	if runtime.GOOS == "linux" && strings.HasPrefix(opts.Master, "https://") && opts.Token != "" {
		path, err := installStandardNginx(ctx, opts, nil)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if p, err := installedNginx(name); err == nil {
		if progress != nil {
			progress("复用本机已有的 Nginx（" + p + "）。")
		}
		return p, nil
	}
	var release []byte
	if runtime.GOOS == "linux" {
		release, _ = os.ReadFile("/etc/os-release")
		if len(release) == 0 {
			release, _ = os.ReadFile("/usr/lib/os-release")
		}
	}
	if strings.HasPrefix(opts.Master, "https://") && opts.Token != "" {
		pkg := nginxPackage(runtime.GOOS, runtime.GOARCH, release)
		if pkg != "" {
			if err := installMasterNginx(ctx, opts, pkg, dest, nil); err == nil {
				return dest, nil
			} else if ctx.Err() != nil {
				return "", ctx.Err()
			} else if progress != nil {
				progress(fmt.Sprintf("Master 的 Nginx 软件包未能使用（%v），改用系统签名源或固定的官方包。", err))
			}
		}
	}
	if runtime.GOOS == "linux" {
		if distro := parseLinuxRelease(release); distro.rpmBased() {
			return installRPMNginx(ctx, distro, progress)
		}
		if err := installDebNginx(ctx, dest, progress); err != nil {
			return "", fmt.Errorf("isolated nginx install failed: %w; select an installed executable with --nginx", err)
		}
	} else if runtime.GOOS == "windows" {
		if err := installWindowsNginx(ctx, dest, progress); err != nil {
			return "", fmt.Errorf("Nginx 安装失败：%w。可用 --nginx 指定已安装的 nginx.exe 后重试", err)
		}
	} else {
		return "", errors.New("unsupported OS")
	}
	return dest, nil
}

func installedNginx(name string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return filepath.Abs(path)
	}
	if runtime.GOOS == "linux" {
		for _, path := range []string{"/usr/sbin/nginx", "/usr/local/nginx/sbin/nginx", "/usr/local/openresty/nginx/sbin/nginx"} {
			if _, err := exec.LookPath(path); err == nil {
				return path, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

const nginxWindowsVersion = "1.30.8"
const nginxWindowsSHA256 = "ccd0c03ff665d4534e6595e455624ededc9eeb11a81a6a128920fcc928be1151"

func installWindowsNginx(ctx context.Context, dest string, progress func(string)) error {
	if progress != nil {
		progress("正在下载 nginx.org 发布的 Windows 软件包（最长两分钟）。")
	}
	u := "https://nginx.org/download/nginx-" + nginxWindowsVersion + ".zip"
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := (&http.Client{CheckRedirect: noRedirect}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("nginx download HTTP %d", res.StatusCode)
	}
	tmp, err := os.CreateTemp("", "ngp-nginx-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := copyNginxPackage(res, tmp, nginxWindowsSHA256)
	if err != nil {
		return err
	}
	return extractWindowsNginx(tmp, n, dest, progress)
}

func extractWindowsNginx(tmp *os.File, n int64, dest string, progress func(string)) error {
	if progress != nil {
		progress("Nginx 软件包 SHA-256 校验通过，正在解压 nginx.exe。")
	}
	z, err := zip.NewReader(tmp, n)
	if err != nil {
		return err
	}
	for _, f := range z.File {
		if f.Name == "nginx-"+nginxWindowsVersion+"/nginx.exe" && f.UncompressedSize64 < 32<<20 {
			reader, err := f.Open()
			if err != nil {
				return err
			}
			defer reader.Close()
			return atomicCopy(dest, reader, 0700)
		}
	}
	return errors.New("nginx.exe not found in pinned official archive")
}
