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
		if err := installDebNginx(dest); err != nil {
			return "", fmt.Errorf("isolated nginx install failed: %w; select an installed executable with --nginx", err)
		}
	} else if runtime.GOOS == "windows" {
		if err := installWindowsNginx(dest); err != nil {
			return "", err
		}
	} else {
		return "", errors.New("unsupported OS")
	}
	return dest, nil
}
func installDebNginx(dest string) error {
	apt, err := exec.LookPath("apt-get")
	if err != nil {
		return errors.New("automatic Linux installation requires Debian/Ubuntu apt indexes")
	}
	dpkg, err := exec.LookPath("dpkg-deb")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ngp-apt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, pkg := range []string{"nginx", "nginx-core"} {
		// apt checks the package digest against authenticated distribution indexes.
		cmd := exec.CommandContext(ctx, apt, "-o", "APT::Get::AllowUnauthenticated=false", "-o", "Acquire::AllowInsecureRepositories=false", "download", pkg)
		cmd.Dir = dir
		if out, e := cmd.CombinedOutput(); e != nil {
			return fmt.Errorf("apt-get download %s: %s", pkg, out)
		}
		files, _ := filepath.Glob(filepath.Join(dir, pkg+"_*.deb"))
		if len(files) != 1 {
			return fmt.Errorf("expected one package for %s", pkg)
		}
		root := filepath.Join(dir, pkg)
		if out, e := exec.CommandContext(ctx, dpkg, "-x", files[0], root).CombinedOutput(); e != nil {
			return fmt.Errorf("dpkg-deb: %s", out)
		}
		p := filepath.Join(root, "usr", "sbin", "nginx")
		f, e := os.Open(p)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		// The package may need system libraries that are not installed yet.
		if out, e := exec.CommandContext(ctx, p, "-v").CombinedOutput(); e != nil {
			f.Close()
			return fmt.Errorf("nginx package runtime dependencies: %s", out)
		}
		err = atomicCopy(dest, f, 0700)
		f.Close()
		return err
	}
	return errors.New("nginx executable missing from distribution packages")
}

const nginxWindowsVersion = "1.30.8"
const nginxWindowsSHA256 = "ccd0c03ff665d4534e6595e455624ededc9eeb11a81a6a128920fcc928be1151"

func installWindowsNginx(dest string) error {
	u := "https://nginx.org/download/nginx-" + nginxWindowsVersion + ".zip"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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
