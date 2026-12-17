package master

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var nginxPackageNames = []string{"debian-13-amd64.deb", "debian-13-arm64.deb", "windows.zip"}

const maxNginxPackageBytes = 32 << 20

func (s *Server) nginxPackage(name string) (*os.File, os.FileInfo, string, error) {
	if !slices.Contains(nginxPackageNames, name) && !nginxReleaseName.MatchString(name) {
		return nil, nil, "", os.ErrNotExist
	}
	path := filepath.Join(s.opts.ArtifactsDir, "nginx", name)
	if strings.Contains(name, "-openresty-") {
		cached := filepath.Join(s.openRestyDir(), name)
		if _, err := os.Stat(cached); err == nil {
			path = cached
		}
	}
	checksum, err := os.ReadFile(path + ".sha256")
	if err != nil {
		return nil, nil, "", err
	}
	expected := strings.TrimSpace(string(checksum))
	if b, err := hex.DecodeString(expected); err != nil || len(b) != sha256.Size {
		return nil, nil, "", errors.New("invalid Nginx package checksum")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, "", err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxNginxPackageBytes {
		_ = file.Close()
		return nil, nil, "", errors.New("invalid Nginx package file or size")
	}
	// Don't offer an older cached archive that depends on the host's glibc.
	if strings.Contains(name, "-openresty-") {
		z, err := zip.NewReader(file, info.Size())
		if err != nil || !slices.ContainsFunc(z.File, func(f *zip.File) bool { return f.Name == "runtime/ld.so" }) {
			file.Close()
			return nil, nil, "", errors.New("请重新下载带运行库的 OpenResty 包")
		}
	}
	return file, info, strings.ToLower(expected), nil
}

func (s *Server) availableNginxPackages() []string {
	names := []string{}
	releases, _ := s.nginxReleases()
	for _, rel := range releases {
		names = append(names, "nginx-linux-"+rel.Arch+"-"+rel.Version)
	}
	for _, name := range nginxPackageNames {
		if file, _, _, err := s.nginxPackage(name); err == nil {
			_ = file.Close()
			names = append(names, name)
		}
	}
	return names
}

func (s *Server) bootstrapNginx(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.consoleIP.allowed(r) || !s.authenticated(r) {
		if err := s.authorizeBootstrap(r); err != nil {
			return nil, err
		}
	}
	name := r.PathValue("package")
	if name == "nginx-linux-amd64" || name == "nginx-linux-arm64" {
		releases, err := s.nginxReleases()
		if err != nil {
			return nil, err
		}
		for _, rel := range releases {
			if name == "nginx-linux-"+rel.Arch && !strings.HasPrefix(rel.Version, "openresty-") {
				return s.serveNginxPackage(w, r, name+"-"+rel.Version, rel.SHA256)
			}
		}
	}
	return s.serveNginxPackage(w, r, name, "")
}

func (s *Server) serveNginxPackage(w http.ResponseWriter, r *http.Request, name, pinned string) (any, error) {
	file, info, expected, err := s.nginxPackage(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, problem(404, "Master 暂无对应的 Nginx 包")
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if pinned != "" && pinned != expected {
		return nil, problem(409, "Nginx 安装包已更换，请刷新版本列表")
	}
	if err := checkPackageHash(file, info.Size(), expected); err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	w.Header().Set("X-NGP-SHA256", expected)
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	// OpenResty bundles are already ZIP-compressed.
	if nginxReleaseName.MatchString(name) && !strings.Contains(name, "-openresty-") {
		w.Header().Add("Vary", "Accept-Encoding")
		if gzipRelease(w, r, file) {
			return nil, nil
		}
	}
	http.ServeContent(w, r, name, info.ModTime(), file)
	return nil, nil
}

func checkPackageHash(file *os.File, size int64, expected string) error {
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(file, maxNginxPackageBytes+1))
	if err != nil {
		return err
	}
	if n != size || hex.EncodeToString(digest.Sum(nil)) != expected {
		return problem(503, "Master 的 Nginx 包校验不匹配")
	}
	return nil
}
