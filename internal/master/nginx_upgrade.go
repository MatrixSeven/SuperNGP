package master

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

var nginxReleaseName = regexp.MustCompile(`^nginx-linux-(amd64|arm64)-((?:openresty-[0-9]{1,4}\.)?[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4})$`)

// Local artifacts and verified official OpenResty packages share the same signing flow.
func (s *Server) nginxReleases() ([]protocol.Release, error) {
	out := []protocol.Release{}
	seen := map[string]bool{}
	for _, dir := range []string{s.openRestyDir(), filepath.Join(s.opts.ArtifactsDir, "nginx")} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if seen[entry.Name()] || (dir == s.openRestyDir() && !strings.Contains(entry.Name(), "-openresty-")) {
				continue
			}
			m := nginxReleaseName.FindStringSubmatch(entry.Name())
			if m == nil || !entry.Type().IsRegular() {
				continue
			}
			f, info, sha, err := s.nginxPackage(entry.Name())
			if err != nil {
				continue
			}
			// Managed ZIPs were checked at download. Don't inflate every
			// archived executable when the inventory is refreshed.
			if dir != s.openRestyDir() {
				err = checkNginxBinary(f, info.Size(), m[1], strings.HasPrefix(m[2], "openresty-"))
			}
			f.Close()
			if err != nil {
				continue
			}
			seen[entry.Name()] = true
			out = append(out, protocol.Release{ID: "nginx-" + sha, Version: m[2], OS: "linux", Arch: m[1], Size: info.Size(), SHA256: sha})
		}
	}
	slices.SortStableFunc(out, func(a, b protocol.Release) int {
		ax, by := strings.HasPrefix(a.Version, "openresty-"), strings.HasPrefix(b.Version, "openresty-")
		if ax != by {
			if ax {
				return 1
			}
			return -1
		}
		return slices.Compare(versionNumbers(strings.TrimPrefix(b.Version, "openresty-")), versionNumbers(strings.TrimPrefix(a.Version, "openresty-")))
	})
	return out, nil
}

func checkNginxBinary(f *os.File, size int64, arch string, bundled bool) error {
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
	check := func(src io.ReaderAt) (*elf.File, error) {
		bin, err := elf.NewFile(src)
		if err != nil || bin.Class != elf.ELFCLASS64 || bin.Machine != machine {
			return nil, errors.New("Nginx 程序架构校验失败")
		}
		return bin, nil
	}
	if !bundled {
		_, err := check(f)
		return err
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return err
	}
	remaining := int64(maxNginxPackageBytes)
	files := make(map[string]bool)
	for _, entry := range z.File {
		if !entry.Mode().IsRegular() || !filepath.IsLocal(entry.Name) || entry.UncompressedSize64 > uint64(remaining) || files[entry.Name] {
			return errors.New("OpenResty 包内容无效或超出机器解压限制")
		}
		remaining -= int64(entry.UncompressedSize64)
		files[entry.Name] = true
	}
	if !files["nginx"] || !files["runtime/ld.so"] || !files["lualib/resty/core.lua"] {
		return errors.New("OpenResty 包缺少程序、加载器或 Lua 运行库")
	}
	loader := map[string]string{"amd64": "ld-linux-x86-64.so.2", "arm64": "ld-linux-aarch64.so.1"}[arch]
	for _, entry := range z.File {
		if entry.Name != "nginx" && !strings.Contains(entry.Name, ".so") {
			continue
		}
		file, err := entry.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(file, maxNginxPackageBytes))
		file.Close()
		if err != nil {
			return err
		}
		bin, err := check(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
		libs, err := bin.ImportedLibraries()
		if err != nil {
			return err
		}
		for _, lib := range libs {
			if lib != loader && !files["lib/"+lib] && !files["runtime/"+lib] {
				return fmt.Errorf("%s 缺少依赖 %s", entry.Name, lib)
			}
		}
	}
	return nil
}

func (s *Server) targetNginx(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ReleaseID string `json:"releaseId"`
		Rollback  bool   `json:"rollback"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if in.Rollback == (in.ReleaseID != "") {
		return nil, problem(400, "请选择要切换的 Nginx 包或回退上一版")
	}
	task := &protocol.NginxUpgrade{Attempt: id(), Status: "pending", Rollback: in.Rollback, ReleaseID: in.ReleaseID}
	if !in.Rollback {
		releases, err := s.nginxReleases()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(releases, func(rel protocol.Release) bool { return rel.ID == in.ReleaseID })
		if i < 0 {
			return nil, problem(404, "Nginx 版本包不存在或平台无效")
		}
		task.Release = &releases[i]
		task.Version = task.Release.Version
	}
	var n Node
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		n, err = activeNode(tx, r.PathValue("id"))
		if err != nil {
			return err
		}
		if n.OS != "linux" || !slices.Contains(n.Capabilities, protocol.NginxUpgradeCapability) {
			return problem(409, "需要已支持 Nginx 升级的 Linux 机器接入程序")
		}
		if nodeStatus(n).Status != "online" || n.recovering() || n.AppliedRevision != n.DesiredRevision {
			return problem(409, "请等待机器在线、恢复完成且配置已同步后再切换")
		}
		if n.NginxUpgrade.Active() || n.UpgradeStatus == "pending" || n.UpgradeStatus == protocol.UpgradeDownloading || n.UpgradeStatus == "staged" {
			return problem(409, "已有升级任务正在执行")
		}
		if err := guardMigration(tx, n.ID); err != nil {
			return err
		}
		if task.Rollback {
			if n.NginxPreviousVersion == "" {
				return problem(409, "没有可回退的 Nginx 版本")
			}
			task.Version = n.NginxPreviousVersion
		} else {
			if strings.HasPrefix(task.Version, "openresty-") && !slices.Contains(n.Capabilities, protocol.OpenRestyUpgradeCapability) {
				return problem(409, "请先升级机器接入程序，再切换 OpenResty")
			}
			if task.Release.Arch != n.Arch {
				return problem(409, "Nginx 安装包与机器架构不匹配")
			}
			if n.NginxReleaseID == task.ReleaseID {
				return problem(409, "已在使用该 Nginx 包")
			}
			key, err := releaseKey(tx)
			if err != nil {
				return err
			}
			task.Release.Sign(ed25519.PrivateKey(key))
		}
		n.NginxUpgrade = task
		return put(tx, "node", n.ID, n)
	})
	if err == nil {
		s.wake(n.ID)
	}
	return nodeStatus(n), err
}

func (n *Node) acceptNginxResult(result *protocol.UpgradeResult) {
	task := n.NginxUpgrade
	if !task.Active() || result == nil || result.Attempt != task.Attempt {
		return
	}
	switch result.Status {
	case protocol.UpgradeDownloading, "switching":
		task.Status = result.Status
	case "failed":
		task.Status, task.Error = "failed", result.Error[:min(len(result.Error), 2048)]
	case "applied":
		expected := protocol.NginxRuntimeVersion(task.Version)
		if task.Rollback {
			expected = task.Version
		}
		if n.NginxVersion != expected || (!task.Rollback && n.NginxReleaseID != task.ReleaseID) {
			task.Status, task.Error = "failed", "机器回报的 Nginx 版本或安装包与目标不符"
		} else {
			task.Status = "applied"
		}
	}
	if !task.Active() {
		task.Release = nil
	}
}
