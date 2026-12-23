package master

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type openRestyCheck struct {
	CheckedAt time.Time                    `json:"checkedAt"`
	Platforms map[string]openRestyPlatform `json:"platforms"`
	Running   bool                         `json:"running"`
}
type openRestyPlatform struct {
	Latest string `json:"latest,omitempty"`
	ETag   string `json:"etag,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (s *Server) openRestyDir() string { return filepath.Join(s.opts.DataDir, "openresty") }

func (s *Server) openRestyStatus() (openRestyCheck, error) {
	st, err := load[openRestyCheck](s.db, "system", "openresty-runtime-check")
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	st.Running = s.openRestyRunning.Load()
	return st, err
}

func (s *Server) startOpenRestyCheck(manual bool) (openRestyCheck, error) {
	st, err := s.openRestyStatus()
	if err != nil || st.Running || (!manual && time.Since(st.CheckedAt) < 24*time.Hour) {
		return st, err
	}
	if s.openRestyRunning.CompareAndSwap(false, true) {
		s.wg.Go(func() {
			defer s.openRestyRunning.Store(false)
			client := &http.Client{Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			if err := s.syncOpenResty(client); err != nil && s.ctx.Err() == nil {
				log.Printf("OpenResty 检查失败 %v", err)
			}
		})
	}
	st.Running = true
	return st, nil
}

func (s *Server) syncOpenResty(client *http.Client) error {
	st, err := s.openRestyStatus()
	if err != nil {
		return err
	}
	if st.Platforms == nil {
		st.Platforms = make(map[string]openRestyPlatform)
	}
	for arch, cpu := range map[string]string{"amd64": "x86_64", "arm64": "aarch64"} {
		p := st.Platforms[arch]
		p.Error = ""
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Minute)
		err := s.syncOpenRestyArch(ctx, client, arch, cpu, &p)
		cancel()
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if err != nil {
			p.Error = err.Error()
			log.Printf("OpenResty %s 检查失败 %v", arch, err)
		}
		st.Platforms[arch] = p
	}
	st.CheckedAt = time.Now().UTC()
	st.Running = false
	return put(s.db, "system", "openresty-runtime-check", st)
}

func (s *Server) syncOpenRestyArch(ctx context.Context, client *http.Client, arch, cpu string, p *openRestyPlatform) error {
	dir := s.openRestyDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	prefix := "nginx-linux-" + arch + "-openresty-"
	base := openRestyRepo + cpu + "/"
	cached := func(v string) bool {
		if v == "" {
			return false
		}
		file, info, expected, err := s.nginxPackage(prefix + v)
		if err != nil {
			return false
		}
		defer file.Close()
		return file.Name() == filepath.Join(dir, prefix+v) && checkPackageHash(file, info.Size(), expected) == nil
	}
	ready := cached(p.Latest)
	if !ready {
		p.ETag = ""
	}
	data, tag, err := repoIndex(ctx, client, base, p.ETag, 16<<20)
	if err != nil {
		return err
	}
	if data != nil {
		files, version, err := latestRPMs(data, cpu)
		if err != nil {
			return err
		}
		download := !ready || version != p.Latest
		p.Latest, p.ETag = version, ""
		if download {
			if err = cacheOpenResty(ctx, client, base, dir, prefix+version, arch, files); err != nil {
				return err
			}
		}
		p.ETag = tag
	}
	return s.pruneOpenResty(prefix)
}

// Only prune the managed cache. A pending upgrade may still need an older file.
func (s *Server) pruneOpenResty(prefix string) error {
	dir := s.openRestyDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var versions []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), prefix) && nginxReleaseName.MatchString(e.Name()) {
			versions = append(versions, strings.TrimPrefix(e.Name(), prefix))
		}
	}
	if len(versions) <= 2 {
		return nil
	}
	slices.SortFunc(versions, func(a, b string) int { return slices.Compare(versionNumbers(b), versionNumbers(a)) })
	nodes, err := list[Node](s.db, "node")
	if err != nil {
		return err
	}
	for _, v := range versions[2:] {
		if slices.ContainsFunc(nodes, func(n Node) bool {
			u := n.NginxUpgrade
			return u.Active() && u.Release != nil && "nginx-linux-"+u.Release.Arch+"-"+u.Release.Version == prefix+v
		}) {
			continue
		}
		for _, ext := range []string{"", ".sha256"} {
			if err := os.Remove(filepath.Join(dir, prefix+v+ext)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("清理旧版 %s 失败 %w", v, err)
			}
		}
	}
	return nil
}
