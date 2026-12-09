package master

import (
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
	if !slices.Contains(nginxPackageNames, name) {
		return nil, nil, "", os.ErrNotExist
	}
	path := filepath.Join(s.opts.ArtifactsDir, "nginx", name)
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
	return file, info, strings.ToLower(expected), nil
}

func (s *Server) availableNginxPackages() []string {
	names := []string{}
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
	file, info, expected, err := s.nginxPackage(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, problem(404, "Master 暂无对应的 Nginx 包")
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(file, maxNginxPackageBytes+1))
	if err != nil {
		return nil, err
	}
	if n != info.Size() || hex.EncodeToString(digest.Sum(nil)) != expected {
		return nil, problem(503, "Master 的 Nginx 包校验不匹配")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	w.Header().Set("X-NGP-SHA256", expected)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, info.ModTime(), file)
	return nil, nil
}
