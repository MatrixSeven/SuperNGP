package master

import (
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type signingKey []byte

func (k signingKey) public() string {
	return base64.StdEncoding.EncodeToString(ed25519.PrivateKey(k).Public().(ed25519.PublicKey))
}
func releaseKey(tx *sql.Tx) (signingKey, error) {
	k, err := load[signingKey](tx, "system", "release-key")
	if errors.Is(err, sql.ErrNoRows) {
		_, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		k = signingKey(priv)
		err = put(tx, "system", "release-key", k)
	}
	if err == nil && len(k) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid stored release signing key")
	}
	return k, err
}

var versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,99}$`)

func normalizeVersion(version string) string {
	version = strings.TrimSpace(version)
	if len(version) > 0 && (version[0] == 'v' || version[0] == 'V') {
		return version[1:]
	}
	return version
}

func (n Node) runningUpgradeTarget() bool {
	target := normalizeVersion(n.ExpectedVersion)
	return target != "" && target == normalizeVersion(n.Version)
}

func (n *Node) settleWorkerUpgrade() {
	if n.ReleaseID == "" {
		return
	}
	switch n.UpgradeStatus {
	case "", "pending", protocol.UpgradeDownloading, "staged":
		// An authenticated version report is enough to rule out a pending
		// switch, even when an older installation has no matching receipt.
		if n.runningUpgradeTarget() {
			n.UpgradeStatus, n.UpgradeError, n.UpgradeTransfer = "current", "", nil
		} else if slices.Contains(n.Capabilities, protocol.DockerCapability) {
			n.UpgradeStatus, n.UpgradeError, n.UpgradeTransfer = "failed", "此节点已改用 Docker，请更新 Worker 镜像并重建容器", nil
		}
	}
}

func (s *Server) releaseRoutes() {
	s.conditionalRoute("GET /api/nginx/openresty", func(http.ResponseWriter, *http.Request) (any, error) { return s.openRestyStatus() })
	s.route("POST /api/nginx/openresty/check", true, func(http.ResponseWriter, *http.Request) (any, error) { return s.startOpenRestyCheck(true) })
	s.conditionalRoute("GET /api/nginx/releases", func(http.ResponseWriter, *http.Request) (any, error) {
		return s.nginxReleases()
	})
	s.route("POST /api/nodes/{id}/nginx-update", true, s.targetNginx)
	s.conditionalRoute("GET /api/releases", func(http.ResponseWriter, *http.Request) (any, error) {
		releases, err := list[protocol.Release](s.db, "release")
		return releaseCatalog(releases), err
	})
	s.route("DELETE /api/releases/{id}", true, s.deleteRelease)
	s.route("POST /api/releases", true, s.uploadRelease)
	s.route("POST /api/nodes/{id}/update", true, s.targetRelease)
	s.conditionalRoute("GET /api/nodes/{id}/upgrades", s.nodeUpgradeHistory)
	s.route("GET "+protocol.ReleasePath+"{id}", false, s.downloadRelease)
}

const maxBinary = 128 << 20

func (s *Server) uploadRelease(w http.ResponseWriter, r *http.Request) (any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBinary+(1<<20))
	if e := r.ParseMultipartForm(2 << 20); e != nil {
		return nil, problem(400, "无效上传或超过 128 MiB")
	}
	defer r.MultipartForm.RemoveAll()
	rel := protocol.Release{Version: strings.TrimSpace(r.FormValue("version")), OS: r.FormValue("os"), Arch: r.FormValue("arch")}
	if !versionPattern.MatchString(rel.Version) || normalizeVersion(rel.Version) == "" {
		return nil, problem(400, "版本或目标平台无效")
	}
	src, _, err := r.FormFile("file")
	if err != nil {
		return nil, problem(400, "缺少 Worker 二进制文件")
	}
	defer src.Close()
	return s.storeRelease(src, rel)
}

// Bundled and uploaded Workers share platform verification, signing and retention.
func (s *Server) storeRelease(src io.Reader, rel protocol.Release) (any, error) {
	dir := filepath.Join(s.opts.DataDir, "releases")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "upload-")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	digest := sha256.New()
	rel.Size, err = io.Copy(io.MultiWriter(f, digest), io.LimitReader(src, maxBinary+1))
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return nil, err
	}
	if ce != nil {
		return nil, ce
	}
	if rel.Size <= 0 || rel.Size > maxBinary {
		return nil, problem(400, "Worker 包大小无效")
	}
	info, e := buildinfo.ReadFile(tmp)
	if e != nil || info.Path != "super-ngp/cmd/worker" {
		return nil, problem(400, "文件不是此项目的 Go Worker 可执行文件")
	}
	settings := map[string]string{}
	for _, kv := range info.Settings {
		settings[kv.Key] = kv.Value
	}
	platform, arch := settings["GOOS"], settings["GOARCH"]
	if (platform != "linux" && platform != "windows") || (arch != "amd64" && arch != "arm64") {
		return nil, problem(400, "发布包的平台不受支持")
	}
	if (rel.OS != "" && rel.OS != platform) || (rel.Arch != "" && rel.Arch != arch) {
		return nil, problem(400, "二进制平台与发布目标不一致")
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	if rel.SHA256 != "" && rel.SHA256 != sum {
		return nil, errors.New("Worker SHA-256 mismatch")
	}
	rel.ID, rel.OS, rel.Arch, rel.SHA256 = id(), platform, arch, sum
	path := filepath.Join(dir, rel.ID)
	if err = os.Rename(tmp, path); err != nil {
		return nil, err
	}
	var retired []string
	err = transaction(s.db, func(tx *sql.Tx) error {
		rs, e := list[protocol.Release](tx, "release")
		if e != nil {
			return e
		}
		version := normalizeVersion(rel.Version)
		for _, old := range rs {
			if rel.OS == old.OS && rel.Arch == old.Arch && version == normalizeVersion(old.Version) {
				return problem(409, "此平台与版本已经发布")
			}
		}
		if slices.ContainsFunc(rs, func(old protocol.Release) bool { return normalizeVersion(old.Version) == version }) &&
			!slices.Contains(recentReleaseVersions(rs), version) {
			return problem(409, "此版本已退出最近两个发布版本")
		}
		k, e := releaseKey(tx)
		if e != nil {
			return e
		}
		rel.Sign(ed25519.PrivateKey(k))
		if err := put(tx, "release", rel.ID, rel); err != nil {
			return err
		}
		retired, err = retireStaleReleases(tx, append(rs, rel))
		return err
	})
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	for _, id := range retired {
		if err := s.unlinkRelease(id); err != nil {
			log.Printf("remove retired release %s: %v", id, err)
		}
	}
	return rel, nil
}
func (s *Server) targetRelease(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ReleaseID string `json:"release_id"`
	}
	if e := read(r, &in); e != nil {
		return nil, e
	}
	node := r.PathValue("id")
	var result Node
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, e := activeNode(tx, node)
		if e != nil {
			return e
		}
		if slices.Contains(n.Capabilities, protocol.DockerCapability) {
			return problem(409, "Docker 节点请更新 Worker 镜像并重建容器")
		}
		if n.recovering() {
			return problem(409, "Worker 正在恢复对账")
		}
		if n.NginxUpgrade.Active() {
			return problem(409, "请等待 Nginx 切换完成")
		}
		rel, e := load[protocol.Release](tx, "release", in.ReleaseID)
		if e != nil {
			return e
		}
		if rel.OS != n.OS || rel.Arch != n.Arch {
			return problem(409, "Worker 平台不匹配")
		}
		version := normalizeVersion(n.Version)
		if version != "" && version == normalizeVersion(rel.Version) {
			return problem(409, "节点已运行版本 %s，无需重复升级", strings.TrimSpace(n.Version))
		}
		releases, e := list[protocol.Release](tx, "release")
		if e != nil {
			return e
		}
		if !slices.Contains(recentReleaseVersions(releases), normalizeVersion(rel.Version)) {
			return problem(409, "请选择最近两个已发布的 Worker 版本")
		}
		started := time.Now().UTC()
		if n.ReleaseID != "" {
			n.settleWorkerUpgrade()
			if n.UpgradeStatus == "pending" || n.UpgradeStatus == protocol.UpgradeDownloading || n.UpgradeStatus == "staged" {
				n.UpgradeStatus = "superseded"
			}
			if e = recordUpgradeHistory(tx, n, "", started); e != nil {
				return e
			}
		}
		n.ReleaseID, n.ExpectedVersion, n.UpgradeStatus, n.UpgradeError = rel.ID, rel.Version, "pending", ""
		n.UpgradeTransfer = nil
		n.UpgradeAttempt = id()
		n.UpgradeStartedAt = &started
		if e = recordUpgradeHistory(tx, n, n.Version, started); e != nil {
			return e
		}
		result = n
		return put(tx, "node", node, n)
	})
	if err == nil {
		s.wake(node)
	}
	return nodeStatus(result), err
}
func (s *Server) downloadRelease(w http.ResponseWriter, r *http.Request) (any, error) {
	node, err := workerIdentity(s.db, r)
	if err != nil {
		return nil, err
	}
	n, err := load[Node](s.db, "node", node)
	if err != nil {
		return nil, err
	}
	if n.recovering() {
		return nil, problem(409, "Worker 正在恢复对账")
	}
	if u := n.NginxUpgrade; u.Active() && u.Release != nil && u.Release.ID == r.PathValue("id") && !n.DetachPending && n.RetiredAt == nil {
		return s.serveNginxPackage(w, r, "nginx-linux-"+u.Release.Arch+"-"+u.Release.Version, u.Release.SHA256)
	}
	if n.ReleaseID == "" || n.ReleaseID != r.PathValue("id") || slices.Contains(n.Capabilities, protocol.DockerCapability) {
		return nil, problem(403, "此版本未分配给节点")
	}
	rel, err := load[protocol.Release](s.db, "release", n.ReleaseID)
	if err != nil {
		return nil, err
	}
	if rel.OS != n.OS || rel.Arch != n.Arch {
		return nil, problem(409, "Worker 平台不匹配")
	}
	f, err := os.Open(filepath.Join(s.opts.DataDir, "releases", rel.ID))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Add("Vary", "Accept-Encoding, "+protocol.ReleaseBaseHeader)
	if s.releaseDelta(w, r, n, rel) {
		return nil, nil
	}
	if gzipRelease(w, r, f) {
		return nil, nil
	}
	w.Header().Set("ETag", `"`+rel.SHA256+`"`)
	http.ServeContent(w, r, "worker", time.Time{}, f)
	return nil, nil
}

// Workers verify the signed size and SHA-256 after HTTP decompression.
func gzipRelease(w http.ResponseWriter, r *http.Request, f io.Reader) bool {
	if r.Method != http.MethodGet || r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
		return false
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(http.StatusOK)
	compressed := gzip.NewWriter(w)
	_, _ = io.Copy(compressed, f)
	_ = compressed.Close()
	return true
}

func acceptsGzip(value string) bool {
	for option := range strings.SplitSeq(value, ",") {
		// Opt in only when gzip is explicitly listed without qualification.
		if strings.EqualFold(strings.TrimSpace(option), "gzip") {
			return true
		}
	}
	return false
}
