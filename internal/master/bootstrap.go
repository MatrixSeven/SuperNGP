package master

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"super-ngp/internal/protocol"
)

// Downloads validate the short-lived enrollment token without consuming it.
func (s *Server) authorizeBootstrap(r *http.Request) error {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 {
		return problem(401, "接入凭据无效")
	}
	var valid int
	err := s.db.QueryRow("SELECT 1 FROM auth WHERE join_hash=? AND expires>unixepoch()", hash(token)).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) {
		return problem(401, "接入凭据无效或已使用")
	}
	return err
}

func workerArtifactName(platform, arch string) string {
	name := "worker-" + platform + "-" + arch
	if platform == "windows" {
		name += ".exe"
	}
	return name
}

func (s *Server) bootstrapWorker(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.authorizeBootstrap(r); err != nil {
		return nil, err
	}
	platform, arch := r.PathValue("os"), r.PathValue("arch")
	if (platform != "linux" && platform != "windows") || (arch != "amd64" && arch != "arm64") {
		return nil, problem(404, "未知平台")
	}
	name := workerArtifactName(platform, arch)
	path := filepath.Join(s.opts.ArtifactsDir, name)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		releases, e := list[protocol.Release](s.db, "release")
		if e != nil {
			return nil, e
		}
		for i := len(releases) - 1; i >= 0; i-- {
			rel := releases[i]
			if rel.OS == platform && rel.Arch == arch {
				f, err = os.Open(filepath.Join(s.opts.DataDir, "releases", rel.ID))
				break
			}
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, problem(404, "此平台未安装 Worker 包，请先上传发布包或配置 artifacts-dir")
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, stat.ModTime(), f)
	return nil, nil
}
