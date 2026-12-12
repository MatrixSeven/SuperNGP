package master

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type migration struct {
	RetirementRevision  int64                           `json:"retirementRevision,omitempty"`
	SourceConfirmed     bool                            `json:"sourceConfirmed,omitempty"`
	DomainRules         []migrationDomainRule           `json:"domainRules,omitempty"`
	HealthChecks        map[string]migrationHealthCheck `json:"healthChecks,omitempty"`
	ProbeVersion        uint64                          `json:"probeVersion,omitempty"`
	ID                  string                          `json:"id"`
	SourceID            string                          `json:"sourceId"`
	TargetID            string                          `json:"targetId"`
	SiteIDs             []string                        `json:"siteIds"`
	AllowLocalUpstreams bool                            `json:"allowLocalUpstreams"`
	Status              string                          `json:"status"`
	SourceRevision      int64                           `json:"sourceRevision"`
	PreviousRevision    int64                           `json:"previousRevision"`
	TargetRevision      int64                           `json:"targetRevision"`
	CreatedAt           time.Time                       `json:"createdAt"`
	VerifiedAddress     string                          `json:"verifiedAddress,omitempty"`
	VerifiedAt          time.Time                       `json:"verifiedAt"`
	LastError           string                          `json:"lastError,omitempty"`
	Probes              []string                        `json:"probes,omitempty"`
}

func (s *Server) migrationRoutes() {
	s.route("GET /api/migrations", true, s.listMigrations)
	s.route("POST /api/migrations", true, s.stageMigration)
	s.route("PUT /api/migrations/{id}/health-checks", true, s.editMigrationHealth)
	s.route("POST /api/migrations/{id}/verify", true, s.verifyMigration)
	s.route("POST /api/migrations/{id}/commit", true, s.commitMigration)
	s.route("POST /api/migrations/{id}/cancel", true, s.cancelMigration)
	s.route("POST /api/migrations/{id}/retire", true, s.retireMigration)
}
func activeMigration(m migration) bool { return m.Status == "staged" || m.Status == "verified" }
func guardMigration(db queryer, node string) error {
	if _, err := activeNode(db, node); err != nil {
		return err
	}
	ms, e := list[migration](db, "migration")
	if e != nil {
		return e
	}
	for _, m := range ms {
		if (activeMigration(m) && (node == m.TargetID || node == m.SourceID)) || (m.Status == "committed" && node == m.SourceID) {
			return problem(409, "节点有正在进行的迁移 %s，请先结束迁移", m.ID)
		}
	}
	return nil
}
func sameRuntimeConfig(a, b protocol.Snapshot) bool {
	normalize := func(s protocol.Snapshot) []byte {
		s.Revision, s.Challenges = 0, nil
		s.Sites = append([]protocol.Site(nil), s.Sites...)
		s.Upstreams = append([]protocol.Upstream(nil), s.Upstreams...)
		// Nginx addresses listeners, upstreams and policies by ID.
		for i := range s.Sites {
			s.Sites[i].Name = ""
			normalizeRoutes(&s.Sites[i])
		}
		for i := range s.Upstreams {
			s.Upstreams[i].Name = ""
		}
		s.AccessPolicies = slices.Clone(s.AccessPolicies)
		for i := range s.AccessPolicies {
			p := &s.AccessPolicies[i]
			p.Name, p.UpdatedAt = "", ""
			p.Entries = slices.Clone(p.Entries)
			for j := range p.Entries {
				p.Entries[j].Note = ""
			}
		}
		slices.SortFunc(s.AccessPolicies, func(a, b protocol.AccessPolicy) int { return strings.Compare(a.ID, b.ID) })
		s.Certificates = append([]protocol.Certificate(nil), s.Certificates...)
		slices.SortFunc(s.Sites, func(a, b protocol.Site) int { return strings.Compare(a.ID, b.ID) })
		slices.SortFunc(s.Upstreams, func(a, b protocol.Upstream) int { return strings.Compare(a.ID, b.ID) })
		slices.SortFunc(s.Certificates, func(a, b protocol.Certificate) int { return strings.Compare(a.ID, b.ID) })
		b, _ := json.Marshal(s)
		return b
	}
	return bytes.Equal(normalize(a), normalize(b))
}
func isLocal(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// A node-specific backend override explicitly identifies the destination's
// local service. A reused loopback target still needs operator confirmation.
func checkMigrationResources(db queryer, node string, site protocol.Site, allowLocal bool) error {
	resolved, upstreams, err := resolveSite(db, site, node)
	if err != nil {
		return err
	}
	if allowLocal || !site.Enabled {
		return nil
	}
	for _, route := range resolved.Routes {
		u, err := url.Parse(route.Target)
		if err == nil && isLocal(u.Hostname()) {
			return problem(409, "服务 %s 的路由 %s 使用本机上游，请先确认目标 Worker 提供相同后端", site.Name, route.Path)
		}
	}
	for _, u := range upstreams {
		if !slices.ContainsFunc(u.Servers, func(v protocol.UpstreamServer) bool { host, _, _ := net.SplitHostPort(v.Address); return isLocal(host) }) {
			continue
		}
		draft, err := load[protocol.Upstream](db, "upstream", u.ID)
		if err != nil {
			return err
		}
		if _, mapped := draft.NodeServers[node]; !mapped {
			return problem(409, "上游 %s 复用本机地址，请配置目标 Worker 的后端覆盖或确认其本机服务", u.Name)
		}
	}
	return nil
}
func (s *Server) stageMigration(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		HealthChecks        map[string]migrationHealthCheck `json:"healthChecks"`
		SourceID            string                          `json:"sourceId"`
		TargetID            string                          `json:"targetId"`
		AllowLocalUpstreams bool                            `json:"allowLocalUpstreams"`
	}
	if e := read(r, &input); e != nil {
		return nil, e
	}
	if input.SourceID == "" || input.TargetID == "" || input.SourceID == input.TargetID {
		return nil, problem(400, "请选择两个不同的节点")
	}
	m := migration{HealthChecks: input.HealthChecks, ID: id(), SourceID: input.SourceID, TargetID: input.TargetID, AllowLocalUpstreams: input.AllowLocalUpstreams, Status: "staged", CreatedAt: time.Now().UTC()}
	err := transaction(s.db, func(tx *sql.Tx) error {
		src, e := load[Node](tx, "node", m.SourceID)
		if e != nil {
			return e
		}
		dst, e := load[Node](tx, "node", m.TargetID)
		if e != nil {
			return e
		}
		if e = guardMigration(tx, src.ID); e != nil {
			return e
		}
		if e = guardMigration(tx, dst.ID); e != nil {
			return e
		}
		if dst.OS == "" || dst.Address == "" {
			return problem(409, "目标节点需要先接入并设置可探测地址")
		}
		// The old machine may be lost or downgraded. Only the destination must
		// currently support every feature of the frozen deployment.
		draft, e := resolveSnapshot(tx, src.ID, func(site protocol.Site) bool { return slices.Contains(site.NodeIDs, src.ID) })
		if e != nil {
			return e
		}
		if src.DesiredRevision == 0 || len(draft.Sites) == 0 {
			return problem(409, "来源节点没有已发布的启用服务")
		}
		old, e := revision(tx, src.ID, src.DesiredRevision)
		if e != nil {
			return e
		}
		if !sameRuntimeConfig(draft, old) {
			return problem(409, "来源节点有未发布的编辑，请先发布或还原")
		}
		current, e := build(tx, dst.ID, nil)
		if e != nil {
			return e
		}
		if dst.DesiredRevision != 0 {
			installed, e := revision(tx, dst.ID, dst.DesiredRevision)
			if e != nil {
				return e
			}
			if !sameRuntimeConfig(current, installed) {
				return problem(409, "目标节点有未发布的编辑，请先发布或还原")
			}
		} else if len(current.Sites) > 0 {
			return problem(409, "请先发布目标节点上的现有服务")
		}
		sites, e := list[protocol.Site](tx, "site")
		if e != nil {
			return e
		}
		for _, site := range sites {
			if slices.Contains(site.NodeIDs, src.ID) {
				if err := checkMigrationResources(tx, dst.ID, site, m.AllowLocalUpstreams); err != nil {
					return err
				}
				m.SiteIDs = append(m.SiteIDs, site.ID)
			}
		}
		snap, e := build(tx, dst.ID, m.SiteIDs)
		if e != nil {
			return e
		}
		if e = stageMigrationRules(tx, src, m, &snap, s.controlHosts(r)); e != nil {
			return e
		}
		if e = checkCapabilities(dst, snap); e != nil {
			return e
		}
		if e = validateHealthChecks(m.HealthChecks, m.SiteIDs, snap); e != nil {
			return e
		}
		if e = preserveChallenges(tx, dst, &snap); e != nil {
			return e
		}
		if _, e = validateRendered(snap); e != nil {
			return e
		}
		m.SourceRevision, m.PreviousRevision = src.DesiredRevision, dst.DesiredRevision
		if e = saveRevision(tx, &dst, snap); e != nil {
			return e
		}
		m.TargetRevision = dst.DesiredRevision
		if e = put(tx, "migration", m.ID, m); e != nil {
			return e
		}
		return migrationReceipts(tx, &m)
	})
	if err == nil {
		s.wake(m.TargetID)
	}
	return m, err
}
func checkStaged(db queryer, m migration) (Node, protocol.Snapshot, error) {
	var snap protocol.Snapshot
	dst, e := load[Node](db, "node", m.TargetID)
	if e != nil {
		return dst, snap, e
	}
	src, e := load[Node](db, "node", m.SourceID)
	if e != nil {
		return dst, snap, e
	}
	if src.DesiredRevision != m.SourceRevision || dst.DesiredRevision != m.TargetRevision {
		return dst, snap, problem(409, "配置版本已变化，请取消并重新准备迁移")
	}
	if nodeStatus(dst).Status != "online" || dst.AppliedRevision != m.TargetRevision || dst.ApplyError != "" {
		return dst, snap, problem(409, "目标节点尚未在线确认迁移版本")
	}
	snap, e = revision(db, dst.ID, m.TargetRevision)
	if e != nil {
		return dst, snap, e
	}
	if e = requireMigrationRules(db, src, m, snap); e != nil {
		return dst, snap, e
	}
	curr, e := build(db, dst.ID, m.SiteIDs)
	if e != nil {
		return dst, snap, e
	}
	if !sameRuntimeConfig(curr, snap) {
		return dst, snap, problem(409, "准备后编辑了服务，请取消并重新准备迁移")
	}
	sites, e := list[protocol.Site](db, "site")
	if e != nil {
		return dst, snap, e
	}
	var assigned []string
	for _, site := range sites {
		if slices.Contains(site.NodeIDs, m.SourceID) {
			if err := checkMigrationResources(db, dst.ID, site, m.AllowLocalUpstreams); err != nil {
				return dst, snap, err
			}
			assigned = append(assigned, site.ID)
		}
	}
	if !slices.Equal(assigned, m.SiteIDs) {
		return dst, snap, problem(409, "来源分配已变化，请重新准备")
	}
	return dst, snap, nil
}
func (s *Server) verifyMigration(_ http.ResponseWriter, r *http.Request) (any, error) {
	key := r.PathValue("id")
	var m migration
	var n Node
	var snap protocol.Snapshot
	var precheckErr error
	// Reserve this attempt before doing network I/O. A concurrent commit
	// cannot reuse an earlier successful probe while the new probe is running.
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		m, err = load[migration](tx, "migration", key)
		if err != nil {
			return err
		}
		if m.Status == "committed" {
			// Keep source protection in place while re-probing the new destination.
			m.invalidateProbes()
			m.Status = "committed"
		} else if activeMigration(m) {
			m.invalidateProbes()
		} else {
			return problem(409, "迁移状态不允许验证")
		}
		n, snap, precheckErr = checkMigrationProbe(tx, m)
		if precheckErr != nil {
			var reason *apiError
			if !errors.As(precheckErr, &reason) {
				return precheckErr
			}
			m.LastError = reason.message
		}
		return put(tx, "migration", key, m)
	})
	if err != nil {
		return nil, err
	}
	if precheckErr != nil {
		return nil, precheckErr
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	probes, probeErr := migrationProbes(ctx, n, snap, m)
	err = transaction(s.db, func(tx *sql.Tx) error {
		latest, err := load[migration](tx, "migration", key)
		if err != nil {
			return err
		}
		if latest.Status != m.Status || latest.ProbeVersion != m.ProbeVersion {
			return problem(409, "迁移状态或健康检查已变化，请重新验证")
		}
		checked, _, err := checkMigrationProbe(tx, m)
		if err != nil {
			return err
		}
		if checked.Address != n.Address || checked.AppliedRevision != n.AppliedRevision {
			return problem(409, "目标探测地址或生效配置在验证时已变更，请重新验证")
		}
		m.Probes = probes
		if probeErr != nil {
			m.LastError = probeErr.Error()
		} else {
			m.VerifiedAddress = n.Address
			if m.Status == "committed" {
				m.TargetRevision = n.AppliedRevision
			} else {
				m.Status = "verified"
			}
			m.VerifiedAt = time.Now().UTC()
		}
		return put(tx, "migration", key, m)
	})
	if err != nil {
		return nil, err
	}
	if probeErr != nil {
		return nil, problem(409, "目标验证失败：%s", probeErr)
	}
	return m, nil
}
func migrationProbes(ctx context.Context, n Node, snap protocol.Snapshot, m migration) ([]string, error) {
	probes := []string{}
	certs := map[string]certRecord{}
	for _, c := range snap.Certificates {
		certs[c.ID] = certRecord{ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM}
	}
	for _, site := range snap.Sites {
		if !slices.Contains(m.SiteIDs, site.ID) {
			continue
		}
		var custom *migrationHealthCheck
		if rule, exists := m.HealthChecks[site.ID]; exists {
			custom = &rule
		}
		requests, err := siteMigrationProbes(site, custom)
		if err != nil {
			return probes, err
		}
		for _, host := range site.Domains {
			if slices.Contains(site.DisabledDomains, host) {
				continue
			}
			host = probeHost(host)
			for _, port := range []int{site.HTTPPort, site.HTTPSPort} {
				if port == 0 {
					continue
				}
				scheme := "http"
				var tlsConf *tls.Config
				if port == site.HTTPSPort {
					scheme = "https"
					tlsConf = tlsConfig(certs[site.CertificateID], host)
				}
				addr := net.JoinHostPort(n.Address, strconv.Itoa(port))
				tr := &http.Transport{Proxy: nil, ForceAttemptHTTP2: site.HTTP2, DisableKeepAlives: true, TLSClientConfig: tlsConf, DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(c, "tcp", addr)
				}}
				client := http.Client{Transport: tr, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
				for _, probe := range requests {
					u := url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: probe.path}
					req, e := http.NewRequestWithContext(ctx, probe.method, u.String(), nil)
					if e != nil {
						return probes, e
					}
					resp, e := client.Do(req)
					if e != nil {
						return probes, fmt.Errorf("%s: %w", u.String(), e)
					}
					resp.Body.Close()
					if scheme == "https" && site.HTTP2 && resp.ProtoMajor != 2 {
						return probes, fmt.Errorf("%s 未能协商 HTTP/2", u.String())
					}
					result, err := probe.result(u.String(), resp.StatusCode)
					probes = append(probes, result)
					if err != nil {
						return probes, err
					}
				}
				tr.CloseIdleConnections()
			}
		}
	}
	if len(probes) == 0 {
		return nil, fmt.Errorf("没有可验证的已启用路由")
	}
	return probes, nil
}
func (s *Server) commitMigration(_ http.ResponseWriter, r *http.Request) (any, error) {
	var m migration
	e := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		m, err = load[migration](tx, "migration", r.PathValue("id"))
		if err != nil {
			return err
		}
		if m.Status != "verified" || time.Since(m.VerifiedAt) > 10*time.Minute {
			return problem(409, "请先在十分钟内完成目标节点验证")
		}
		dst, _, err := checkStaged(tx, m)
		if err != nil {
			return err
		}
		if dst.Address != m.VerifiedAddress {
			return problem(409, "目标探测地址已变更，请重新验证")
		}
		for _, id := range m.SiteIDs {
			site, e := load[protocol.Site](tx, "site", id)
			if e != nil {
				return e
			}
			site.NodeIDs = slices.DeleteFunc(site.NodeIDs, func(v string) bool { return v == m.SourceID })
			if !slices.Contains(site.NodeIDs, m.TargetID) {
				site.NodeIDs = append(site.NodeIDs, m.TargetID)
			}
			if e = put(tx, "site", id, site); e != nil {
				return e
			}
		}
		// The source still serves its frozen revision through DNS propagation.
		m.Status = "committed"
		return put(tx, "migration", m.ID, m)
	})
	return m, e
}
func (s *Server) cancelMigration(_ http.ResponseWriter, r *http.Request) (any, error) {
	var m migration
	e := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		m, err = load[migration](tx, "migration", r.PathValue("id"))
		if err != nil {
			return err
		}
		if !activeMigration(m) {
			return problem(409, "只有准备中或已验证的迁移可取消")
		}
		dst, err := load[Node](tx, "node", m.TargetID)
		if err != nil {
			return err
		}
		var snap protocol.Snapshot
		if m.PreviousRevision != 0 {
			snap, err = revision(tx, dst.ID, m.PreviousRevision)
			if err != nil {
				return err
			}
		} else {
			snap.LogPolicy, err = logPolicy(tx)
			if err != nil {
				return err
			}
		}
		// Keep newly issued certificate versions and any inflight challenges when cancelling a stage.
		if err = refreshSnapshotCertificates(tx, &snap); err != nil {
			return err
		}
		if _, err = snapshotCertificates(snap); err != nil {
			return err
		}
		if err = preserveChallenges(tx, dst, &snap); err != nil {
			return err
		}
		if err = saveRevision(tx, &dst, snap); err != nil {
			return err
		}
		m.Status = "cancelled"
		return put(tx, "migration", m.ID, m)
	})
	if e == nil {
		s.wake(m.TargetID)
	}
	return m, e
}
func (s *Server) retireMigration(_ http.ResponseWriter, r *http.Request) (any, error) {
	var m migration
	e := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		m, err = load[migration](tx, "migration", r.PathValue("id"))
		if err != nil {
			return err
		}
		if m.Status != "committed" {
			return problem(409, "请先提交已验证的迁移")
		}
		src, e := load[Node](tx, "node", m.SourceID)
		if e != nil {
			return e
		}
		if _, _, err := checkCommitted(tx, m, false); err != nil {
			return err
		}
		snap, e := revision(tx, src.ID, src.DesiredRevision)
		if e != nil {
			return e
		}
		snap = filterSites(snap, func(site protocol.Site) bool { return !slices.Contains(m.SiteIDs, site.ID) })
		if e = saveRevision(tx, &src, snap); e != nil {
			return e
		}
		m.Status = "retired"
		m.RetirementRevision = src.DesiredRevision
		return put(tx, "migration", m.ID, m)
	})
	if e == nil {
		s.wake(m.SourceID)
	}
	return m, e
}
