package master

import (
	"crypto/x509"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

var domainPattern = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func domainOK(name string, wild bool) bool {
	if wild {
		name = strings.TrimPrefix(name, "*.")
	}
	return len(name) <= 253 && domainPattern.MatchString(name)
}
func (s *Server) configRoutes() {
	s.streamRoutes()
	s.route("GET /api/services", true, func(w http.ResponseWriter, r *http.Request) (any, error) {
		type serviceRow struct {
			protocol.Site
			RouteKinds []string `json:"routeKinds"`
		}
		sites, err := list[protocol.Site](s.db, "site")
		if err != nil {
			return nil, err
		}
		rows := make([]serviceRow, 0, len(sites))
		summary := r.URL.Query().Get("view") == "summary"
		for _, site := range sites {
			normalizeRoutes(&site)
			kinds := worker.RouteKinds(site)
			if summary {
				site.ManagedIngress = nil
				site.LocalIngress = ""
			}
			rows = append(rows, serviceRow{site, kinds})
		}
		if summary {
			return conditionalJSON(w, r, rows)
		}
		return rows, nil
	})
	s.route("GET /api/services/{id}", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		site, err := load[protocol.Site](s.db, "site", r.PathValue("id"))
		normalizeRoutes(&site)
		return site, err
	})
	s.conditionalRoute("GET /api/upstreams", func(http.ResponseWriter, *http.Request) (any, error) {
		return list[protocol.Upstream](s.db, "upstream")
	})
	for _, method := range []string{"POST", "PUT"} {
		suffix := ""
		if method == "PUT" {
			suffix = "/{id}"
		}
		s.route(method+" /api/services"+suffix, true, s.saveSite)
		s.route(method+" /api/upstreams"+suffix, true, s.saveUpstream)
	}
	s.lifecycleRoutes()
	s.route("POST /api/services/switch-certificate", true, s.switchServiceCertificates)
	s.route("GET /api/services/{id}/certificate-options", true, s.serviceCertificateOptions)
	s.route("GET /api/services/{id}/preview", true, s.servicePreview)
	s.route("PUT /api/services/{id}/domain-state", true, s.setDomainState)
	s.route("GET /api/services/{id}/domain-notes", true, s.getDomainNotes)
	s.route("PUT /api/services/{id}/domain-notes", true, s.saveDomainNote)
	s.route("PUT /api/services/{id}/ip-access", true, s.saveIPAccess)
	s.upstreamRoutes()
	s.accessPolicyRoutes()
	s.blacklistRoutes()
	s.route("GET /api/log-policy", true, func(http.ResponseWriter, *http.Request) (any, error) { return logPolicy(s.db) })
	s.route("PUT /api/log-policy", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var p protocol.LogPolicy
		if e := read(r, &p); e != nil {
			return nil, e
		}
		if p.MaxMegabytes < 1 || p.MaxMegabytes > 4096 || p.KeepFiles < 1 || p.KeepFiles > 100 || !slices.Contains([]string{"", "debug", "info", "notice", "warn", "error", "crit", "alert", "emerg"}, p.ErrorLevel) {
			return nil, problem(400, "日志大小、保留数或级别无效")
		}
		if _, _, err := worker.RuntimeLimits(p, "linux"); err != nil {
			return nil, problem(400, "Nginx 并发配置无效：%s", err)
		}
		p.HTTPExtra = strings.TrimSpace(p.HTTPExtra)
		if err := worker.ValidateHTTPExtra(p.HTTPExtra); err != nil {
			return nil, problem(400, "全局 http 片段无效：%s", err)
		}
		return p, put(s.db, "system", "logPolicy", p)
	})
	s.route("POST /api/log-policy/publish-rotation", true, s.publishLogRotation)
	s.route("GET /api/nodes/{id}/preview", true, s.preview)
	s.conditionalRoute("GET /api/publish/status", s.publishStatus)
	s.route("GET /api/nodes/{id}/revisions", true, s.revisions)
	s.route("POST /api/publish", true, s.publish)
	s.route("POST /api/nodes/{id}/publish", true, s.publish)
	s.route("POST /api/nodes/{id}/rollback", true, s.rollback)
	s.migrationRoutes()
}
func ok() any { return map[string]bool{"ok": true} }
func defaultLogPolicy() protocol.LogPolicy {
	return protocol.LogPolicy{Enabled: true, MaxMegabytes: 32, KeepFiles: 5, ErrorLevel: "warn"}
}
func logPolicy(db queryer) (protocol.LogPolicy, error) {
	p, err := load[protocol.LogPolicy](db, "system", "logPolicy")
	if errors.Is(err, sql.ErrNoRows) {
		return defaultLogPolicy(), nil
	}
	return p, err
}

// A rotation-only publish keeps each machine's active sites and runtime limits.
func (s *Server) publishLogRotation(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		NodeID           string `json:"nodeId"`
		ExpectedRevision int64  `json:"expectedRevision"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	var published int64
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, err := activeNode(tx, input.NodeID)
		if err != nil {
			return err
		}
		if n.AppliedRevision != n.DesiredRevision || n.AppliedRevision != input.ExpectedRevision {
			return problem(409, "机器配置已变化或仍在同步，请刷新后重试")
		}
		if err = guardMigration(tx, n.ID); err != nil {
			return err
		}
		policy, err := logPolicy(tx)
		if err != nil {
			return err
		}
		var snapshot protocol.Snapshot
		if n.AppliedRevision == 0 {
			snapshot, err = buildSnapshot(tx, n.ID, false, func(protocol.Site) bool { return false })
		} else {
			snapshot, err = revision(tx, n.ID, n.AppliedRevision)
		}
		if err != nil {
			return err
		}
		if n.AppliedRevision > 0 && snapshot.LogPolicy.MaxMegabytes == policy.MaxMegabytes && snapshot.LogPolicy.KeepFiles == policy.KeepFiles {
			published = n.AppliedRevision
			return nil
		}
		snapshot.LogPolicy.MaxMegabytes, snapshot.LogPolicy.KeepFiles = policy.MaxMegabytes, policy.KeepFiles
		if err = checkCapabilities(n, snapshot); err != nil {
			return err
		}
		if _, err = validateRendered(snapshot); err != nil {
			return err
		}
		if err = saveRevision(tx, &n, snapshot); err != nil {
			return err
		}
		published = n.DesiredRevision
		return nil
	})
	if err == nil && published != input.ExpectedRevision {
		s.wake(input.NodeID)
	}
	return map[string]int64{"revision": published}, err
}
func objectID(db queryer, r *http.Request, kind string) (string, error) {
	path := r.PathValue("id")
	if path == "" {
		return id(), nil
	}
	var exists int
	return path, db.QueryRow("SELECT 1 FROM objects WHERE kind=? AND id=?", kind, path).Scan(&exists)
}
func validateRendered(snap protocol.Snapshot) (string, error) {
	if snap.Revision == 0 {
		snap.Revision = 1
	}
	out, e := worker.Render(snap, "/managed/revisions/"+strconv.FormatInt(snap.Revision, 10), previewPort(snap), "preview", true)
	if e != nil {
		return "", problem(400, "Nginx 配置无效：%s", e)
	}
	return out, nil
}

// Pick a preview-only loopback probe port distinct from managed listeners.
func previewPort(snap protocol.Snapshot) int {
	port := 18999
	for _, stream := range snap.Streams {
		if stream.Protocol == "tcp" && stream.Port == port {
			port = 0
			break
		}
	}
	for _, site := range snap.Sites {
		if site.HTTPPort == port || site.HTTPSPort == port {
			port = 0
			break
		}
	}
	if port == 0 {
		used := map[int]bool{}
		for _, stream := range snap.Streams {
			if stream.Protocol == "tcp" {
				used[stream.Port] = true
			}
		}
		for _, site := range snap.Sites {
			used[site.HTTPPort] = true
			used[site.HTTPSPort] = true
		}
		for p := 18000; p <= 65535; p++ {
			if !used[p] {
				port = p
				break
			}
		}
	}
	return port
}

func (s *Server) servicePreview(_ http.ResponseWriter, r *http.Request) (any, error) {
	nodeID, siteID := r.URL.Query().Get("node"), r.PathValue("id")
	var snap, applied, desired protocol.Snapshot
	var warnings []string
	err := transaction(s.db, func(tx *sql.Tx) error {
		item, err := load[protocol.Site](tx, "site", siteID)
		if err != nil {
			return err
		}
		if nodeID == "" && len(item.NodeIDs) == 1 {
			nodeID = item.NodeIDs[0]
		}
		if nodeID == "" || !slices.Contains(item.NodeIDs, nodeID) {
			return problem(400, "请选择承载该服务的机器")
		}
		node, err := activeNode(tx, nodeID)
		if err != nil {
			return err
		}
		if node.AppliedRevision != 0 {
			applied, err = revision(tx, nodeID, node.AppliedRevision)
			if err != nil {
				warnings = append(warnings, "无法读取生效版本，内容不可比")
			}
		}
		if node.DesiredRevision != 0 {
			desired, err = revision(tx, nodeID, node.DesiredRevision)
			if err != nil {
				warnings = append(warnings, "无法读取目标版本，内容不可比")
			}
		}
		snap, err = build(tx, nodeID, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	render := func(view protocol.Snapshot) (string, error) {
		if len(view.Sites) == 0 {
			return "", nil
		}
		if slices.ContainsFunc(view.Sites, func(site protocol.Site) bool {
			return site.ID == siteID && site.LocalIngress != ""
		}) {
			const warning = "本地引用仅展示 include 路径，机器上的文件内容不可比"
			if !slices.Contains(warnings, warning) {
				warnings = append(warnings, warning)
			}
		}
		view.Revision, view.Challenges = 1, nil
		return worker.RenderServiceServers(view, "/managed/revisions/1", previewPort(view), siteID)
	}
	cfg, err := render(snap)
	if err != nil {
		return nil, problem(400, "Nginx 配置无效：%s", err)
	}
	current, err := render(applied)
	if err != nil {
		warnings = append(warnings, "无法渲染生效版本，内容不可比")
	}
	target, err := render(desired)
	if err != nil {
		warnings = append(warnings, "无法渲染目标版本，内容不可比")
	}
	return map[string]string{"config": cfg, "desiredConfig": target, "appliedConfig": current, "comparisonWarning": strings.Join(warnings, "。")}, nil
}
func checkRuntimeCapabilities(n Node, snap protocol.Snapshot) error {
	if err := checkStreams(n, snap.Streams); err != nil {
		return err
	}
	if snap.LogPolicy.HTTPExtra != "" && !slices.Contains(n.Capabilities, protocol.HTTPExtraCapability) {
		return problem(409, "机器 %s 需要升级后才能下发全局 http 片段", n.Name)
	}
	procs, conns, err := worker.RuntimeLimits(snap.LogPolicy, n.OS)
	if err != nil {
		return problem(400, "Nginx 并发配置无效：%s", err)
	}
	if (procs != "1" || conns != 1024) && !slices.Contains(n.Capabilities, protocol.RuntimeLimitsCapability) {
		return problem(409, "Worker %s 尚未报告 Nginx 并发配置能力", n.Name)
	}
	for _, ch := range snap.Challenges {
		if protocol.HostIP(ch.Domain).IsValid() && !slices.Contains(n.Capabilities, protocol.IPCertificateCapability) {
			return problem(409, "机器 %s 需要升级后才能验证 IP %s", n.Name, ch.Domain)
		}
		if ch.IPv6 && !slices.Contains(n.Capabilities, protocol.IPv6Capability) {
			return problem(409, "Worker %s 无法在 IPv6 上提供 %s 的 HTTP-01 验证", n.Name, ch.Domain)
		}
	}
	for _, site := range snap.Sites {
		if !site.Enabled {
			continue
		}
		if site.Protection != nil {
			if !slices.Contains(n.Capabilities, protocol.ProtectionCapability) {
				return problem(409, "机器 %s 需要升级后才能发布 HTTP 防护", n.Name)
			}
			if site.Protection.Rate != nil && !slices.Contains(n.Capabilities, protocol.RateLimitCapability) {
				return problem(409, "机器 %s 的限流需要 Nginx 1.17.6 以上版本并启用 limit_req 模块", n.Name)
			}
			if slices.ContainsFunc(site.Protection.Lists, func(ref protocol.NetworkRef) bool { return ref.Drop }) && !slices.Contains(n.Capabilities, protocol.GeoDropCapability) {
				return problem(409, "机器 %s 请升级接入程序以使用 444，或改用 403", n.Name)
			}
			if len(site.Protection.Lists) > 0 && !slices.Contains(n.Capabilities, protocol.IPBlacklistCapability) {
				return problem(409, "机器 %s 缺少 Nginx geo 模块", n.Name)
			}
		}
		ipHTTPS := site.HTTPSPort != 0 && protocol.HasIPHost(site.Domains)
		ipv6Host := slices.ContainsFunc(site.Domains, func(domain string) bool { return protocol.HostIP(domain).Is6() })
		if (ipHTTPS || ipv6Host) && !slices.Contains(n.Capabilities, protocol.IPCertificateCapability) {
			return problem(409, "机器 %s 需要升级后才能发布 IP 服务 %s", n.Name, site.Name)
		}
		if (site.IPv6 || site.ListensIPv6()) && !slices.Contains(n.Capabilities, protocol.IPv6Capability) {
			return problem(409, "Worker %s 无法为服务 %s 监听 IPv6，请检查版本和本机 IPv6 地址", n.Name, site.Name)
		}
		if site.HTTPPort > 0 && site.HTTPListenIPv6() != site.IPv6 && !slices.Contains(n.Capabilities, protocol.HTTPIPv6Capability) {
			return problem(409, "机器 %s 需要升级后才能分别设置服务 %s 的 HTTP 和 HTTPS 地址族", n.Name, site.Name)
		}
		if site.MaxBodyMiB > 1 && !slices.Contains(n.Capabilities, protocol.BodySizeCapability) {
			return problem(409, "Worker %s 尚未报告自定义上传上限能力，无法发布服务 %s", n.Name, site.Name)
		}
	}
	return nil
}

func (s *Server) saveSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var site protocol.Site
	if err := read(r, &site); err != nil {
		return nil, err
	}
	site.Name = strings.TrimSpace(site.Name)
	if p := site.Protection; p != nil {
		for i := range p.Lists {
			p.Lists[i].Drop = false
			p.Lists[i].Digest = ""
		}
		if len(p.Lists)+len(p.Blocks) == 0 && p.Maintenance == nil && p.Rate == nil {
			site.Protection = nil
		}
	}
	normalizeRoutes(&site)
	if site.Name == "" || len(site.Name) > 128 || len(site.Domains) == 0 || len(site.Domains) > 100 || len(site.Routes) > 100 || len(site.NodeIDs) > 1024 {
		return nil, problem(400, "服务名称、域名、路由或节点数量无效")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		var e error
		site.ID, e = objectID(tx, r, "site")
		if e != nil {
			return e
		}
		var previousDomains []string
		if r.Method == http.MethodPut {
			current, err := load[protocol.Site](tx, "site", site.ID)
			if err != nil {
				return err
			}
			site.IPAccess = current.IPAccess
			site.DisabledDomains = current.DisabledDomains
			previousDomains = current.Domains
		} else {
			policy, err := worker.NormalizeIPAccess(site.IPAccess)
			if err != nil {
				return problem(400, "%s", err)
			}
			site.IPAccess = policy
		}
		for _, n := range site.NodeIDs {
			if _, e := mappingNode(tx, n); e != nil {
				return e
			}
		}
		for i, d := range site.Domains {
			site.Domains[i] = protocol.CanonicalHost(d)
			if ip := protocol.HostIP(site.Domains[i]); ip.IsValid() {
				site.IPv6 = site.IPv6 || ip.Is6()
			} else if !domainOK(site.Domains[i], true) {
				return problem(400, "域名或 IP 地址无效")
			}
		}
		site.DisabledDomains = slices.DeleteFunc(site.DisabledDomains, func(domain string) bool {
			return !slices.Contains(site.Domains, domain)
		})
		if site.CertificateID != "" {
			if _, e := load[certRecord](tx, "certificate", site.CertificateID); e != nil {
				return problem(400, "证书不存在")
			}
		}
		if err := validateSiteDraft(tx, site); err != nil {
			return err
		}
		if slices.ContainsFunc(previousDomains, func(host string) bool { return !slices.Contains(site.Domains, host) }) {
			if err := pruneDomainNotes(tx, site); err != nil {
				return err
			}
		}
		return put(tx, "site", site.ID, site)
	})
	return site, err
}
func (s *Server) saveUpstream(_ http.ResponseWriter, r *http.Request) (any, error) {
	var u protocol.Upstream
	if err := read(r, &u); err != nil {
		return nil, err
	}
	if strings.TrimSpace(u.Name) == "" || len(u.Name) > 128 || len(u.Servers) > 1024 {
		return nil, problem(400, "上游名称或服务器数量无效")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		var e error
		u.ID, e = objectID(tx, r, "upstream")
		if e != nil {
			return e
		}
		if e = validateUpstreamDraft(tx, u); e != nil {
			return e
		}
		return put(tx, "upstream", u.ID, u)
	})
	return u, err
}
func build(db queryer, node string, extra []string) (protocol.Snapshot, error) {
	return buildSnapshot(db, node, true, func(site protocol.Site) bool {
		return slices.Contains(site.NodeIDs, node) || slices.Contains(extra, site.ID)
	})
}

// buildSelected resolves just the named sites already assigned to node. Certificate
// activation can use this projection without publishing unrelated draft edits.
func buildSelected(db queryer, node string, siteIDs []string) (protocol.Snapshot, error) {
	return buildSnapshot(db, node, false, func(site protocol.Site) bool {
		return slices.Contains(site.NodeIDs, node) && slices.Contains(siteIDs, site.ID)
	})
}
func buildSnapshot(db queryer, node string, includeStreams bool, include func(protocol.Site) bool) (protocol.Snapshot, error) {
	snap, err := resolveSnapshot(db, node, include)
	if err != nil {
		return snap, err
	}
	if includeStreams {
		snap.Streams, err = nodeStreams(db, node)
		if err != nil {
			return snap, err
		}
	}
	n, err := activeNode(db, node)
	if err != nil {
		return snap, err
	}
	return snap, checkCapabilities(n, snap)
}
func resolveSnapshot(db queryer, node string, include func(protocol.Site) bool) (protocol.Snapshot, error) {
	var snap protocol.Snapshot
	p, e := logPolicy(db)
	if e != nil {
		return snap, e
	}
	if node != "" {
		n, err := mappingNode(db, node)
		if err != nil {
			return snap, err
		}
		if err = preserveBlacklist(db, n, &snap); err != nil {
			return snap, err
		}
		if n.OS == "windows" {
			p.WorkerProcesses = "1"
		} else if p.WorkerProcesses == "" && n.OS == "linux" && slices.Contains(n.Capabilities, protocol.RuntimeLimitsCapability) {
			// Pin the Linux default in new snapshots. An empty field in old
			// snapshots must keep its original meaning during rollback.
			p.WorkerProcesses = "auto"
		}
	}
	snap.LogPolicy = p
	sites, e := snapshotSites(db)
	if e != nil {
		return snap, e
	}
	rules, err := geoRules(db)
	if err != nil {
		return snap, err
	}
	ups := map[string]bool{}
	certs := map[string]*x509.Certificate{}
	policies := map[string]bool{}
	for _, site := range sites {
		if !site.Enabled || !include(site) {
			continue
		}
		resolved, upstreams, err := resolveSite(db, site, node)
		if err != nil {
			return snap, err
		}
		applyGeoRule(&resolved, node, rules)
		if err := collectAccessPolicies(db, &snap, resolved, policies); err != nil {
			return snap, err
		}
		snap.Sites = append(snap.Sites, resolved)
		for _, u := range upstreams {
			if !ups[u.ID] {
				snap.Upstreams = append(snap.Upstreams, u)
				ups[u.ID] = true
			}
		}
		if site.HTTPSPort > 0 {
			cert := certs[site.CertificateID]
			if cert == nil {
				c, err := snapshotRef[certRecord](db, "certificate", site.CertificateID)
				if err != nil {
					return snap, err
				}
				if c.KeyPEM == "" || c.ChainPEM == "" {
					return snap, problem(409, "服务 %s 的证书尚未签发", site.Name)
				}
				cert, err = leaf(c)
				if err != nil {
					return snap, problem(409, "服务 %s：证书与私钥无效或不匹配", site.Name)
				}
				certs[site.CertificateID] = cert
				snap.Certificates = append(snap.Certificates, protocol.Certificate{ID: c.ID, ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM})
			}
			if err := usableLeaf(cert, site.Domains); err != nil {
				return snap, problem(409, "服务 %s：%s", site.Name, err)
			}
		}
	}
	return snap, nil
}
func (s *Server) preview(_ http.ResponseWriter, r *http.Request) (any, error) {
	node := r.PathValue("id")
	var cfg, desiredCfg, appliedCfg string
	var sites []protocol.Site
	var warnings []string
	hasLocal := func(snap protocol.Snapshot) bool {
		return slices.ContainsFunc(snap.Sites, func(site protocol.Site) bool { return site.LocalIngress != "" })
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, e := activeNode(tx, node)
		if e != nil {
			return e
		}
		snap, e := build(tx, node, nil)
		if e != nil {
			return e
		}
		sites = snap.Sites
		cfg, e = renderPublishPreview(snap)
		if e != nil {
			return e
		}
		local := hasLocal(snap)
		renderHistory := func(rev int64, label string) string {
			if rev == 0 {
				return ""
			}
			history, err := revision(tx, node, rev)
			if err == nil {
				local = local || hasLocal(history)
				if text, err := renderPublishPreview(history); err == nil {
					return text
				}
			}
			warnings = append(warnings, "无法预览"+label+"版本，内容不可比")
			return ""
		}
		desiredCfg = renderHistory(n.DesiredRevision, "目标")
		appliedCfg = renderHistory(n.AppliedRevision, "生效")
		if local {
			warnings = append(warnings, "本地引用仅展示 include 路径，机器上的文件内容不可比")
		}
		return nil
	})
	return map[string]any{"config": cfg, "desiredConfig": desiredCfg, "appliedConfig": appliedCfg, "sites": sites, "comparisonWarning": strings.Join(warnings, "。")}, err
}
func (s *Server) publish(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		NodeIDs []string `json:"nodeIds"`
	}
	if id := r.PathValue("id"); id != "" {
		in.NodeIDs = []string{id}
	} else {
		if e := read(r, &in); e != nil {
			return nil, e
		}
	}
	if len(in.NodeIDs) == 0 {
		return nil, problem(400, "请选择发布目标")
	}
	out := map[string]int64{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		for _, key := range in.NodeIDs {
			if out[key] != 0 {
				continue
			}
			n, e := load[Node](tx, "node", key)
			if e != nil {
				return e
			}
			if err := guardMigration(tx, key); err != nil {
				return err
			}
			snap, e := build(tx, key, nil)
			if e != nil {
				return e
			}
			if e = preserveChallenges(tx, n, &snap); e != nil {
				return e
			}
			if _, e = validateRendered(snap); e != nil {
				return e
			}
			if e = saveRevision(tx, &n, snap); e != nil {
				return e
			}
			out[key] = n.DesiredRevision
		}
		return nil
	})
	if err == nil {
		s.wake(in.NodeIDs...)
	}
	return map[string]any{"revisions": out}, err
}
func preserveChallenges(tx *sql.Tx, n Node, snap *protocol.Snapshot) error {
	if n.DesiredRevision == 0 {
		return nil
	}
	old, err := revision(tx, n.ID, n.DesiredRevision)
	if err == nil {
		snap.Challenges = old.Challenges
	}
	return err
}

func preserveBlacklist(db queryer, n Node, snap *protocol.Snapshot) error {
	if n.DesiredRevision == 0 {
		return nil
	}
	current, err := revision(db, n.ID, n.DesiredRevision)
	if err == nil {
		snap.BlockedSources, snap.BlacklistExemptHosts = current.BlockedSources, current.BlacklistExemptHosts
	}
	return err
}
func (s *Server) rollback(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct{ Revision int64 }
	if e := read(r, &in); e != nil {
		return nil, e
	}
	node := r.PathValue("id")
	var rev int64
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, e := load[Node](tx, "node", node)
		if e != nil {
			return e
		}
		if e = guardMigration(tx, node); e != nil {
			return e
		}
		snap, e := revision(tx, node, in.Revision)
		if e != nil {
			return e
		}
		if e = checkExistingSites(tx, snap); e != nil {
			return e
		}
		if e = preserveBlacklist(tx, n, &snap); e != nil {
			return e
		}
		if e = checkCapabilities(n, snap); e != nil {
			return e
		}
		if e = preserveChallenges(tx, n, &snap); e != nil {
			return e
		}
		if e = saveRevision(tx, &n, snap); e != nil {
			return e
		}
		rev = n.DesiredRevision
		return nil
	})
	if err == nil {
		s.wake(node)
	}
	return map[string]any{"revision": rev}, err
}
func (s *Server) revisions(_ http.ResponseWriter, r *http.Request) (any, error) {
	node := r.PathValue("id")
	n, err := load[Node](s.db, "node", node)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query("SELECT id,created FROM revisions WHERE worker=? ORDER BY id DESC LIMIT 100", node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var rev, stamp int64
		if err = rows.Scan(&rev, &stamp); err != nil {
			return nil, err
		}
		status := "historical"
		switch {
		case rev == n.AppliedRevision:
			status = "applied"
		case rev == n.AttemptedRevision && n.ApplyError != "":
			status = "failed"
		case rev == n.DesiredRevision:
			status = "pending"
		}
		result = append(result, map[string]any{"revision": rev, "createdAt": time.Unix(stamp, 0).UTC(), "status": status})
	}
	return result, rows.Err()
}

func checkExistingSites(tx *sql.Tx, snap protocol.Snapshot) error {
	for _, stream := range snap.Streams {
		if _, err := load[streamDraft](tx, "stream", stream.ID); errors.Is(err, sql.ErrNoRows) {
			return problem(409, "历史版本含已删除的四层入口 %s，无法应用该版本", stream.Name)
		} else if err != nil {
			return err
		}
	}
	for _, site := range snap.Sites {
		if _, err := load[protocol.Site](tx, "site", site.ID); errors.Is(err, sql.ErrNoRows) {
			return problem(409, "历史版本含已删除的服务 %s，无法回退到该版本", site.Name)
		} else if err != nil {
			return err
		}
	}
	for _, cert := range snap.Certificates {
		var exists int
		err := tx.QueryRow("SELECT 1 FROM objects WHERE kind='certificate' AND id=?", cert.ID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return problem(409, "历史版本含已删除的证书 %s，无法应用该版本", cert.ID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) reapplyNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Expected int64 `json:"expectedRevision"`
	}
	if r.ContentLength != 0 {
		if e := read(r, &in); e != nil {
			return nil, e
		}
	}
	id := r.PathValue("id")
	var rev int64
	e := transaction(s.db, func(tx *sql.Tx) error {
		if e := guardMigration(tx, id); e != nil {
			return e
		}
		n, e := activeNode(tx, id)
		if e != nil {
			return e
		}
		if in.Expected != 0 && in.Expected != n.DesiredRevision {
			return problem(409, "节点目标版本已变化，请刷新后确认")
		}
		if n.DesiredRevision == 0 {
			return problem(409, "此 Worker 尚无已发布配置")
		}
		if n.recovering() {
			return problem(409, "请先完成节点恢复对账")
		}
		snap, e := revision(tx, id, n.DesiredRevision)
		if e != nil {
			return e
		}
		if e = validateReapply(tx, n, snap); e != nil {
			return e
		}
		if e = saveRevision(tx, &n, snap); e != nil {
			return e
		}
		rev = n.DesiredRevision
		return nil
	})
	if e == nil {
		s.wake(id)
	}
	return map[string]int64{"revision": rev}, e
}

func validateReapply(tx *sql.Tx, n Node, snap protocol.Snapshot) error {
	active, err := activeCertificateNodes(tx)
	if err != nil {
		return err
	}
	if len(snap.Challenges) > 0 || active[n.ID] {
		return problem(409, "节点有 HTTP-01 验证任务，请完成清理后重试")
	}
	if err = checkExistingSites(tx, snap); err != nil {
		return err
	}
	if err = checkCapabilities(n, snap); err != nil {
		return err
	}
	_, err = validateRendered(snap)
	return err
}
