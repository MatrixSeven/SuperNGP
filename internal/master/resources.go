package master

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

// Master keeps ownership and paths in drafts. A runnable snapshot contains
// the concrete resources that the addressed Worker is allowed to use.
func resolveUpstream(u protocol.Upstream, node string) (protocol.Upstream, error) {
	if node != "" && u.Scope == "workers" && !slices.Contains(u.NodeIDs, node) {
		return u, problem(409, "上游 %s 未分配给 Worker %s", u.Name, node)
	}
	if override, ok := u.NodeServers[node]; ok {
		u.Servers = override
	} else if node == "" && len(u.Servers) == 0 {
		// An unassigned site draft may refer to a group with per-node backends only.
		for _, servers := range u.NodeServers {
			u.Servers = servers
			break
		}
	}
	if len(u.Servers) == 0 {
		return u, problem(400, "上游 %s 在 Worker %s 上没有后端地址", u.Name, node)
	}
	u.Scope, u.NodeIDs, u.NodeServers = "", nil, nil
	return u, nil
}

func normalizeRoutes(site *protocol.Site) {
	if site.Routes == nil {
		site.Routes = []protocol.Route{}
	}
}

func resolveSite(db queryer, draft protocol.Site, node string) (protocol.Site, []protocol.Upstream, error) {
	site := draft
	if draft.Protection != nil {
		p := *draft.Protection
		p.Lists = slices.Clone(p.Lists)
		for i, ref := range p.Lists {
			item, err := snapshotRef[networkList](db, networkKind, ref.ID)
			if err != nil {
				return site, nil, problem(400, "IP 数据集不存在，请重新选择")
			}
			if item.Policy != nil {
				return site, nil, problem(400, "地区规则请在安全与拦截中设置")
			}
			p.Lists[i].Drop = false
			p.Lists[i].Digest = item.Digest
		}
		site.Protection = &p
	}
	site.NodeIDs = nil
	if site.ManagedIngress != nil && site.RedirectHTTPS {
		if site.HTTPPort == 0 || site.HTTPSPort == 0 {
			return site, nil, problem(400, "HTTP 跳转 HTTPS 需要同时开启两个监听端口")
		}
		if strings.TrimSpace(site.ManagedIngress.HTTP) != "" {
			return site, nil, problem(400, "启用自动跳转前，请清空 HTTP 自定义配置")
		}
		status := site.RedirectHTTPSStatus
		switch status {
		case 0:
			status = 308
		case 301, 308:
		default:
			return site, nil, problem(400, "HTTPS 跳转状态码须为 301 或 308")
		}
		port := ""
		if site.HTTPSPort != 443 {
			port = fmt.Sprintf(":%d", site.HTTPSPort)
		}
		ingress := *site.ManagedIngress
		redirect := fmt.Sprintf("return %d https://$host%s$request_uri;", status, port)
		ingress.HTTP = "    location / { " + redirect + " }"
		if site.AccessPolicyID != "" {
			// Run the reusable access policy before entering the redirect location.
			ingress.HTTP = "    location / { try_files \"\" @ngp_https_redirect; }\n" +
				"    location @ngp_https_redirect { " + redirect + " }"
		}
		// Publish as a managed server body so already deployed Workers can apply it.
		site.ManagedIngress = &ingress
		site.RedirectHTTPS, site.RedirectHTTPSStatus = false, 0
	}
	site.Routes = slices.Clone(draft.Routes)
	normalizeRoutes(&site)
	var upstreams []protocol.Upstream
	seen := map[string]bool{}
	for i := range site.Routes {
		route := &site.Routes[i]
		if route.Type == "static" {
			path := route.StaticPaths[node]
			if node == "" {
				// Only used to check an unassigned draft. No placeholder goes to a Worker.
				path = "/draft/site"
				for _, p := range route.StaticPaths {
					path = p
					break
				}
			}
			if path == "" {
				return site, nil, problem(409, "服务 %s 的路由 %s 缺少 Worker %s 对应的静态目录", site.Name, route.Path, node)
			}
			route.StaticPath = path
		}
		route.StaticPaths = nil
		if route.UpstreamID == "" || seen[route.UpstreamID] {
			continue
		}
		u, err := snapshotRef[protocol.Upstream](db, "upstream", route.UpstreamID)
		if errors.Is(err, sql.ErrNoRows) {
			return site, nil, problem(400, "服务 %s 的路由 %s 引用了不存在的上游", site.Name, route.Path)
		}
		if err != nil {
			return site, nil, err
		}
		u, err = resolveUpstream(u, node)
		if err != nil {
			return site, nil, err
		}
		upstreams = append(upstreams, u)
		seen[u.ID] = true
	}
	return site, upstreams, nil
}

func mappingNode(db queryer, id string) (Node, error) {
	n, err := activeNode(db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return n, problem(400, "Worker %s 不存在", id)
	}
	return n, err
}

func validateSiteDraft(db queryer, site protocol.Site) error {
	if err := checkSiteStreams(db, site); err != nil {
		return err
	}
	for _, route := range site.Routes {
		if route.StaticPath != "" {
			return problem(400, "请通过 staticPaths 按 Worker 配置静态目录")
		}
		if len(route.StaticPaths) > 1024 || (len(route.StaticPaths) > 0 && route.Type != "static") {
			return problem(400, "静态目录映射只适用于静态路由，最多 1024 台 Worker")
		}
		for id, path := range route.StaticPaths {
			n, err := mappingNode(db, id)
			if err != nil {
				return err
			}
			if err = worker.ValidateStaticPath(path, n.OS); err != nil {
				return problem(400, "Worker %s 的静态目录无效：%s", n.Name, err)
			}
		}
	}
	nodes := site.NodeIDs
	if len(nodes) == 0 {
		nodes = []string{""}
	}
	for _, id := range nodes {
		resolved, ups, err := resolveSite(db, site, id)
		if err != nil {
			return err
		}
		resolved.Enabled = true
		snap := protocol.Snapshot{Sites: []protocol.Site{resolved}, Upstreams: ups}
		if err := collectAccessPolicies(db, &snap, resolved, make(map[string]bool)); err != nil {
			return err
		}
		// Site editing may precede issuance. Publication checks the real key pair.
		if resolved.CertificateID != "" {
			snap.Certificates = []protocol.Certificate{{ID: resolved.CertificateID}}
		}
		if _, err = validateRendered(snap); err != nil {
			return err
		}
	}
	return nil
}
func validateUpstreamDraft(db queryer, u protocol.Upstream) error {
	if len(u.NodeIDs) > 1024 || len(u.NodeServers) > 1024 {
		return problem(400, "上游 Worker 数量超过上限")
	}
	switch u.Scope {
	case "", "shared":
		if len(u.NodeIDs) > 0 {
			return problem(400, "共享上游无需绑定 Worker，指派节点请选 workers 范围")
		}
		if len(u.Servers) == 0 {
			return problem(400, "共享上游需要默认后端地址")
		}
	case "workers":
		if len(u.NodeIDs) == 0 {
			return problem(400, "节点上游需要至少选择一台 Worker")
		}
	default:
		return problem(400, "上游范围须为 shared 或 workers")
	}
	validateServers := func(servers []protocol.UpstreamServer) error {
		if len(servers) == 0 || len(servers) > 1024 {
			return problem(400, "每组后端地址数量应为 1 到 1024")
		}
		check := u
		check.Scope, check.NodeIDs, check.NodeServers = "", nil, nil
		check.Servers = servers
		_, err := renderUpstreamConfig(check)
		return err
	}
	if len(u.Servers) > 0 {
		if err := validateServers(u.Servers); err != nil {
			return err
		}
	}
	for _, id := range u.NodeIDs {
		if _, err := mappingNode(db, id); err != nil {
			return err
		}
		if _, err := resolveUpstream(u, id); err != nil {
			return err
		}
	}
	for id, servers := range u.NodeServers {
		if _, err := mappingNode(db, id); err != nil {
			return err
		}
		if u.Scope == "workers" && !slices.Contains(u.NodeIDs, id) {
			return problem(400, "上游后端覆盖了绑定范围以外的 Worker %s", id)
		}
		if err := validateServers(servers); err != nil {
			return err
		}
	}
	streams, err := list[streamDraft](db, "stream")
	if err != nil {
		return err
	}
	for _, stream := range streams {
		if stream.UpstreamID == u.ID {
			if _, err := resolveStreamUpstream(u, stream); err != nil {
				return err
			}
		}
	}
	sites, err := list[protocol.Site](db, "site")
	if err != nil {
		return err
	}
	for _, site := range sites {
		if !slices.ContainsFunc(site.Routes, func(r protocol.Route) bool { return r.UpstreamID == u.ID }) {
			continue
		}
		for _, id := range site.NodeIDs {
			if _, err := resolveUpstream(u, id); err != nil {
				return problem(409, "服务 %s 仍引用此上游：%s", site.Name, err)
			}
		}
	}
	return nil
}
func checkCapabilities(n Node, snap protocol.Snapshot) error {
	if len(snap.BlockedSources) != 0 && !slices.Contains(n.Capabilities, protocol.IPBlacklistCapability) {
		return problem(409, "Worker %s 尚未报告 %s 能力，请升级后下发黑名单", n.Name, protocol.IPBlacklistCapability)
	}
	for _, u := range snap.Upstreams {
		if u.OriginTLS != nil && !slices.Contains(n.Capabilities, protocol.OriginTLSCapability) {
			return problem(409, "Worker %s 尚未报告 %s 能力，请升级后开启上游证书校验", n.Name, protocol.OriginTLSCapability)
		}
		if u.Keepalive > 0 && !slices.Contains(n.Capabilities, protocol.UpstreamKeepaliveCapability) {
			return problem(409, "Worker %s 未报告 %s 能力，无法应用上游 %s 的 Keepalive 配置", n.Name, protocol.UpstreamKeepaliveCapability, u.Name)
		}
	}
	if err := checkRuntimeCapabilities(n, snap); err != nil {
		return err
	}
	for _, site := range snap.Sites {
		if !site.Enabled {
			continue
		}
		check := func(needed bool, feature string) error {
			if needed && !slices.Contains(n.Capabilities, feature) {
				return problem(409, "Worker %s 尚未报告 %s 能力，请检查 Worker 和 Nginx 版本后发布服务 %s", n.Name, feature, site.Name)
			}
			return nil
		}
		if err := check(site.HSTS || site.MaxBodyMiB == -1 || site.RedirectHTTPS && site.RedirectHTTPSStatus == 301, protocol.HTTPPolicyCapability); err != nil {
			return err
		}
		if site.IPAccess != nil {
			if err := check(true, protocol.IPAccessCapability); err != nil {
				return err
			}
			if err := check(site.IPAccess.SourceHeader != "", protocol.IPRealCapability); err != nil {
				return err
			}
		}
		if len(site.AccessPolicyIDs()) > 0 && !slices.Contains(n.Capabilities, protocol.AccessControlCapability) {
			return problem(409, "Worker %s 未报告 %s 能力，请升级 Worker 后发布服务 %s", n.Name, protocol.AccessControlCapability, site.Name)
		}
		if err := check(site.HTTP2, "http2"); err != nil {
			return err
		}
		if err := check(site.LocalIngress != "", protocol.LocalIngressCapability); err != nil {
			return err
		}
		if err := check(site.ManagedIngress != nil, protocol.ManagedIngressCapability); err != nil {
			return err
		}
		if err := check(len(site.ServerNamePatterns) > 0 || site.DefaultHTTPS, protocol.ServerNameRoutingCapability); err != nil {
			return err
		}
		if err := check(len(site.DisabledDomains) != 0, protocol.DomainStateCapability); err != nil {
			return err
		}
		for _, r := range site.Routes {
			if err := check(r.OriginTLS != nil, protocol.OriginTLSCapability); err != nil {
				return err
			}
			if err := check(r.CacheStatic, protocol.HTTPPolicyCapability); err != nil {
				return err
			}
			if err := check(r.Match == "exact" || r.ProxyHost != "", protocol.RouteTuningCapability); err != nil {
				return err
			}
			if err := check(r.SSE, "sse"); err != nil {
				return err
			}
			if err := check(r.Type == "static", "static"); err != nil {
				return err
			}
			if r.Type == "static" {
				if err := worker.ValidateStaticPath(r.StaticPath, n.OS); err != nil {
					return problem(409, "Worker %s 的静态目录无效：%s", n.Name, err)
				}
			}
		}
	}
	return nil
}
