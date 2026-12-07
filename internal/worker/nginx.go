package worker

import (
	"archive/zip"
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
	"time"
)

// Only the executable is extracted. The managed prefix supplies all configuration,
// logs, certificate material and temporary paths independently of the OS service.
func resolveNginx(dataDir, explicit string) (string, error) {
	return selectNginx(context.Background(), dataDir, explicit, nil)
}

func selectNginx(ctx context.Context, dataDir, explicit string, progress func(string)) (string, error) {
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
		return dest, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return filepath.Abs(p)
	}
	if runtime.GOOS == "linux" {
		for _, p := range []string{"/usr/sbin/nginx", "/usr/local/nginx/sbin/nginx"} {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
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
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != nginxWindowsSHA256 {
		return errors.New("nginx archive SHA256 mismatch")
	}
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
