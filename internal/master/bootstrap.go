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
	_, _, err := s.bootstrapIdentity(r)
	return err
}

func (s *Server) bootstrapIdentity(r *http.Request) (string, string, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 {
		return "", "", problem(401, "接入凭据无效")
	}
	var machine string
	err := s.db.QueryRow("SELECT worker FROM auth WHERE join_hash=? AND expires>unixepoch()", hash(token)).Scan(&machine)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", problem(401, "接入凭据无效或已使用")
	}
	return machine, token, err
}

func (s *Server) bootstrapLinuxScript(w http.ResponseWriter, r *http.Request) (any, error) {
	machine, token, err := s.bootstrapIdentity(r)
	if err != nil {
		return nil, err
	}
	mode := r.URL.Query().Get("mode")
	if mode != "service" && mode != "foreground" {
		return nil, problem(400, "无效的接入方式")
	}
	node, err := activeNode(s.db, machine)
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=super-ngp.sh")
	_, _ = w.Write([]byte(makeLinuxBootstrap(s.baseURL(r), node.ID, node.Name, token, mode)))
	return nil, nil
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
	releases, err := list[protocol.Release](s.db, "release")
	if err != nil {
		return nil, err
	}
	var f *os.File
	for _, release := range releaseCatalog(releases) {
		if release.OS == platform && release.Arch == arch {
			f, err = os.Open(filepath.Join(s.opts.DataDir, "releases", release.ID))
			if err == nil {
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	if f == nil {
		f, err = os.Open(filepath.Join(s.opts.ArtifactsDir, name))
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
