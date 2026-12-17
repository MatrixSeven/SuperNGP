package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const maxNginxPackage = 32 << 20

func nginxPackage(goos, arch string, release []byte) string {
	if arch != "amd64" && arch != "arm64" {
		return ""
	}
	if goos == "windows" {
		return "windows.zip"
	}
	if goos != "linux" {
		return ""
	}
	distro := parseLinuxRelease(release)
	if distro.id == "debian" && distro.version == "13" {
		return "debian-13-" + arch + ".deb"
	}
	return ""
}

type linuxRelease struct {
	id, like, version string
}

func parseLinuxRelease(release []byte) linuxRelease {
	var info linuxRelease
	for _, line := range strings.Split(string(release), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		switch k {
		case "ID":
			info.id = v
		case "ID_LIKE":
			info.like = v
		case "VERSION_ID":
			info.version = v
		}
	}
	return info
}

func copyNginxPackage(res *http.Response, w io.Writer, expected string) (int64, error) {
	hash, err := hex.DecodeString(expected)
	if err != nil || len(hash) != sha256.Size {
		return 0, errors.New("missing or invalid package SHA-256")
	}
	if res.ContentLength > maxNginxPackage {
		return 0, errors.New("Nginx package exceeds 32 MiB")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(res.Body, maxNginxPackage+1))
	if err != nil {
		return 0, err
	}
	if n == 0 || n > maxNginxPackage || res.ContentLength >= 0 && n != res.ContentLength {
		return 0, errors.New("invalid Nginx package length")
	}
	if !bytes.Equal(h.Sum(nil), hash) {
		return 0, errors.New("Nginx package SHA-256 mismatch")
	}
	return n, nil
}

func masterNginxResponse(ctx context.Context, opts LocalOptions, pkg string, transport http.RoundTripper) (*http.Response, error) {
	master, err := url.Parse(opts.Master)
	if err != nil || master.Scheme != "https" || master.Host == "" || master.User != nil || master.RawQuery != "" || master.Fragment != "" || opts.Token == "" {
		return nil, errors.New("Nginx package download requires an enrolled Master's HTTPS address and join token")
	}
	if opts.Progress != nil {
		opts.Progress("正在从 Master 下载 " + pkg + " 并校验 SHA-256。")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(opts.Master, "/")+"/api/bootstrap/nginx/"+pkg, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	resp, err := (&http.Client{Transport: transport, CheckRedirect: noRedirect}).Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("Master 软件包 HTTP 404: %w", os.ErrNotExist)
		}
		return nil, fmt.Errorf("Master 软件包 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// New Linux enrollments prefer the platform build. A Master without one
// returns 404, preserving the existing system / distro selection path.
func installStandardNginx(ctx context.Context, opts LocalOptions, transport http.RoundTripper) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	resp, err := masterNginxResponse(ctx, opts, "nginx-linux-"+runtime.GOARCH, transport)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	expected := resp.Header.Get("X-NGP-SHA256")
	path, err := nginxInstallPath(opts.DataDir, "nginx-"+expected)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nginx-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, err = copyNginxPackage(resp, file, expected)
	if err == nil {
		err = file.Chmod(0700)
	}
	if ce := file.Close(); err == nil {
		err = ce
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func installMasterNginx(ctx context.Context, opts LocalOptions, pkg, dest string, transport http.RoundTripper) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	resp, err := masterNginxResponse(ctx, opts, pkg, transport)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	expected := resp.Header.Get("X-NGP-SHA256")
	if pkg == "windows.zip" && !strings.EqualFold(expected, nginxWindowsSHA256) {
		return errors.New("Windows archive differs from the pinned official SHA-256")
	}
	dir, err := os.MkdirTemp("", "ngp-master-nginx-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file, err := os.CreateTemp(dir, "nginx-*")
	if err != nil {
		return err
	}
	defer file.Close()
	n, err := copyNginxPackage(resp, file, expected)
	if err != nil {
		return err
	}
	if pkg == "windows.zip" {
		return extractWindowsNginx(file, n, dest, opts.Progress)
	}
	if opts.Progress != nil {
		opts.Progress("校验通过，正在解压并验证 Debian Nginx。")
	}
	dpkg, err := exec.LookPath("dpkg-deb")
	if err != nil {
		return err
	}
	installed, err := extractDebNginx(ctx, dpkg, file.Name(), filepath.Join(dir, "extract"), dest)
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("Master package contains no nginx executable")
	}
	return nil
}
