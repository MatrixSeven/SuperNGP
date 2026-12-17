package worker

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"super-ngp/internal/protocol"
)

var (
	identifier        = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)
	domainPattern     = regexp.MustCompile(`^(?:\*\.)?(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	pathPattern       = regexp.MustCompile(`^/[a-zA-Z0-9/._~%+-]*$`)
	challengeValue    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,512}$`)
	serverNamePattern = regexp.MustCompile(`^~[A-Za-z0-9_.^+*?()\[\]|:\\=-]+[$]?$`)
)

func nginxPath(path string) (string, error) {
	s := filepath.ToSlash(path)
	if strings.ContainsAny(s, "\x00\r\n$\"\\") {
		return "", fmt.Errorf("unsupported character in Nginx file path %q", s)
	}
	return "\"" + s + "\"", nil
}
func validDomain(s string) bool {
	return protocol.HostIP(s).IsValid() || len(s) <= 253 && domainPattern.MatchString(s)
}

func nginxHost(s string) string {
	if ip := protocol.HostIP(s); ip.Is6() {
		return "[" + ip.String() + "]"
	}
	return s
}
func safeHost(s string) bool {
	return net.ParseIP(s) != nil || (!strings.Contains(s, "*") && validDomain(s))
}
func checkPort(p int) bool { return p > 0 && p <= 65535 }

// RenderUpstream renders the resolved block exactly as it appears in nginx.conf.
func RenderUpstream(u protocol.Upstream) (string, error) {
	var b strings.Builder
	if err := renderUpstream(&b, u); err != nil {
		return "", err
	}
	return b.String(), nil
}

func renderUpstream(b *strings.Builder, u protocol.Upstream) error {
	if !identifier.MatchString(u.ID) {
		return errors.New("上游 ID 仅允许字母、数字、下划线和短横线，最长 100 个字符")
	}
	if u.Keepalive < 0 || u.Keepalive > 4096 {
		return errors.New("keepalive 连接数须在 0–4096 之间")
	}
	if u.KeepaliveRequests < 0 || u.KeepaliveRequests > 100000 {
		return errors.New("keepalive_requests 须在 0–100000 之间")
	}
	if u.KeepaliveTimeoutSeconds < 0 || u.KeepaliveTimeoutSeconds > 3600 {
		return errors.New("keepalive_timeout 须在 0–3600 秒之间")
	}
	if u.Keepalive == 0 && (u.KeepaliveRequests != 0 || u.KeepaliveTimeoutSeconds != 0) {
		return errors.New("配置请求数或空闲超时前，请先填写 keepalive 连接数")
	}
	if len(u.Servers) == 0 {
		return errors.New("上游需要至少一个后端地址")
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("上游协议 %q 无效，请选 HTTP 或 HTTPS", u.Scheme)
	}
	if err := validateOriginTLS(u.OriginTLS, u.Scheme == "https"); err != nil {
		return err
	}
	fmt.Fprintf(b, "  upstream ngp_%s {\n", u.ID)
	switch u.Algorithm {
	case "", "round_robin":
	case "least_conn", "ip_hash":
		fmt.Fprintf(b, "    %s;\n", u.Algorithm)
	default:
		return fmt.Errorf("不支持的负载均衡算法 %q", u.Algorithm)
	}
	for i, s := range u.Servers {
		h, p, err := net.SplitHostPort(s.Address)
		port, e := strconv.Atoi(p)
		if err != nil || e != nil || !checkPort(port) || !safeHost(h) {
			return fmt.Errorf("第 %d 个后端地址无效，请填写主机和端口", i+1)
		}
		if s.Weight < 0 || s.Weight > 65535 {
			return fmt.Errorf("第 %d 个后端的权重须在 0–65535 之间", i+1)
		}
		weight := s.Weight
		if weight == 0 {
			weight = 1
		}
		fmt.Fprintf(b, "    server %s weight=%d max_fails=2 fail_timeout=10s", net.JoinHostPort(h, strconv.Itoa(port)), weight)
		if s.Backup {
			if u.Algorithm == "ip_hash" {
				return errors.New("ip_hash 算法不支持备用后端")
			}
			b.WriteString(" backup")
		}
		b.WriteString(";\n")
	}
	if u.Keepalive > 0 {
		fmt.Fprintf(b, "    keepalive %d;\n", u.Keepalive)
	}
	if u.KeepaliveRequests > 0 {
		fmt.Fprintf(b, "    keepalive_requests %d;\n", u.KeepaliveRequests)
	}
	if u.KeepaliveTimeoutSeconds > 0 {
		fmt.Fprintf(b, "    keepalive_timeout %ds;\n", u.KeepaliveTimeoutSeconds)
	}
	b.WriteString("  }\n")
	return nil
}
func routeTarget(r protocol.Route, ups map[string]protocol.Upstream) (string, error) {
	if (r.Target == "") == (r.UpstreamID == "") {
		return "", errors.New("route needs exactly one target or upstream")
	}
	if r.UpstreamID != "" {
		u, ok := ups[r.UpstreamID]
		if !ok {
			return "", fmt.Errorf("unknown upstream %q", r.UpstreamID)
		}
		scheme := u.Scheme
		if scheme == "" {
			scheme = "http"
		}
		target := scheme + "://ngp_" + u.ID
		if r.StripPrefix {
			target += "/"
		}
		return target, nil
	}
	u, err := url.Parse(r.Target)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || !safeHost(u.Hostname()) || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("invalid proxy target")
	}
	if u.Port() != "" {
		p, e := strconv.Atoi(u.Port())
		if e != nil || !checkPort(p) {
			return "", errors.New("invalid proxy port")
		}
	}
	p := u.EscapedPath()
	if p != "" && !pathPattern.MatchString(p) {
		return "", errors.New("invalid proxy target path")
	}
	if r.StripPrefix && p == "" {
		p = "/"
	}
	return u.Scheme + "://" + u.Host + p, nil
}

func routeBlock(b *strings.Builder, r protocol.Route, ups map[string]protocol.Upstream, routeIndex int, policy routePolicy) error {
	if !pathPattern.MatchString(r.Path) || r.TimeoutSeconds < 0 || r.TimeoutSeconds > 86400 {
		return errors.New("invalid route path or timeout")
	}
	if r.Match != "" && r.Match != "prefix" && r.Match != "exact" {
		return errors.New("route match must be prefix or exact")
	}
	if r.CacheStatic && (r.Type == "static" || r.SSE) {
		return errors.New("缓存静态响应仅适用于非 SSE 的反向代理路由")
	}
	if r.OriginTLS != nil && (r.Type == "static" || r.UpstreamID != "") {
		return errors.New("路由的证书校验仅用于 HTTPS 目标，上游组请在组内配置")
	}
	switch r.Type {
	case "static":
		if r.Match == "exact" || r.ProxyHost != "" {
			return errors.New("static routes use a directory prefix and cannot set a proxy Host")
		}
		return staticBlock(b, r, routeIndex, policy.access)
	case "", "proxy":
	default:
		return fmt.Errorf("unknown route type %q", r.Type)
	}
	if r.StaticPath != "" || len(r.StaticPaths) > 0 || r.Index != "" || r.SPAFallback {
		return errors.New("proxy routes cannot set static directory fields")
	}
	if r.SSE && r.WebSocket {
		return errors.New("SSE and WebSocket require separate routes")
	}
	target, err := routeTarget(r, ups)
	if err != nil {
		return err
	}
	timeout := r.TimeoutSeconds
	if timeout == 0 {
		timeout = 60
	}
	host := "$host"
	if r.ProxyHost != "" {
		u, err := url.Parse("http://" + r.ProxyHost)
		if err != nil || u.Host != r.ProxyHost || !safeHost(u.Hostname()) || strings.HasSuffix(r.ProxyHost, ":") {
			return errors.New("invalid upstream Host")
		}
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			if err != nil || !checkPort(port) {
				return errors.New("invalid upstream Host port")
			}
		}
		host = r.ProxyHost
	}
	location := r.Path
	if r.Match == "exact" {
		location = "= " + location
	}
	fmt.Fprintf(b, "    location %s {\n      proxy_pass %s;\n      proxy_http_version 1.1;\n", location, target)
	if r.UpstreamID != "" {
		fmt.Fprintf(b, "      set $ngp_upstream_id '%s';\n", r.UpstreamID)
	}
	writeAccessRules(b, policy.access, "      ")
	fmt.Fprintf(b, "      proxy_set_header Host %s;\n      proxy_set_header X-Real-IP $remote_addr;\n      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n      proxy_set_header X-Forwarded-Proto $scheme;\n", host)
	if policy.hsts {
		b.WriteString("      proxy_hide_header Strict-Transport-Security;\n")
		// SSE sets its own add_header directives, which replace server-level inheritance.
		if policy.tls && r.SSE {
			b.WriteString("      " + hstsHeader + "\n")
		}
	}
	if r.CacheStatic {
		writeAssetCacheLocation(b, policy.revision)
	}
	origin := r.OriginTLS
	if r.UpstreamID != "" {
		origin = ups[r.UpstreamID].OriginTLS
	} else if err := validateOriginTLS(origin, strings.HasPrefix(target, "https://")); err != nil {
		return err
	}
	if strings.HasPrefix(target, "https://") {
		if err := writeOriginTLS(b, policy.revisionDir, origin); err != nil {
			return err
		}
	}
	if r.WebSocket {
		connection := "$ngp_connection"
		if ups[r.UpstreamID].Keepalive > 0 {
			connection = "$ngp_keepalive_connection"
		}
		fmt.Fprintf(b, "      proxy_set_header Upgrade $http_upgrade;\n      proxy_set_header Connection %s;\n", connection)
	} else {
		b.WriteString("      proxy_set_header Connection \"\";\n")
	}
	readTimeout := timeout
	if r.SSE {
		if r.TimeoutSeconds == 0 {
			readTimeout = 3600
		}
		b.WriteString("      proxy_buffering off;\n      proxy_cache off;\n      proxy_ignore_headers X-Accel-Buffering;\n      proxy_hide_header Cache-Control;\n      add_header Cache-Control \"no-store, no-transform\" always;\n      add_header X-Accel-Buffering no always;\n      gzip off;\n      proxy_set_header Accept-Encoding \"\";\n")
	}
	fmt.Fprintf(b, "      proxy_connect_timeout %ds;\n      proxy_send_timeout %ds;\n      proxy_read_timeout %ds;\n    }\n", timeout, timeout, readTimeout)
	return nil
}

// Render returns the exact file used by nginx -t, without including private key contents.
// revisionDir is the target directory that holds the PEM files referenced in the preview.
func Render(s protocol.Snapshot, revisionDir string, port int, instance string, stub bool) (string, error) {
	return render(s, revisionDir, port, instance, stub, localConfig{})
}
func render(s protocol.Snapshot, revisionDir string, port int, instance string, stub bool, local localConfig) (string, error) {
	return renderConfig(s, revisionDir, port, instance, stub, local, "", nil)
}

// RenderServiceServers renders the same snapshot as the machine preview and
// returns the service's ingress includes, shared body and server blocks.
func RenderServiceServers(s protocol.Snapshot, revisionDir string, port int, siteID string) (string, error) {
	var servers strings.Builder
	_, err := renderConfig(s, revisionDir, port, "preview", true, localConfig{}, siteID, &servers)
	return servers.String(), err
}

func renderConfig(s protocol.Snapshot, revisionDir string, port int, instance string, stub bool, local localConfig, siteID string, servers *strings.Builder) (string, error) {
	if err := local.validate(); err != nil {
		return "", err
	}
	processes, connections, err := RuntimeLimits(s.LogPolicy, local.OS)
	if err != nil {
		return "", err
	}
	errFile, err := local.logFile("error.log")
	if err != nil {
		return "", err
	}
	accessFile, err := local.logFile("access.log")
	if err != nil {
		return "", err
	}
	if s.Revision <= 0 || !checkPort(port) || !identifier.MatchString(instance) {
		return "", errors.New("invalid revision, probe port or instance")
	}
	if _, err := nginxPath(revisionDir); err != nil {
		return "", err
	}
	level := s.LogPolicy.ErrorLevel
	if level == "" {
		level = "warn"
	}
	switch level {
	case "debug", "info", "notice", "warn", "error", "crit", "alert", "emerg":
	default:
		return "", errors.New("invalid error log level")
	}
	var b strings.Builder
	if len(s.Streams) > 0 && local.streamModule != "" {
		path, err := nginxPath(local.streamModule)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "load_module %s;\n", path)
	}
	if local.NginxUser != "" {
		fmt.Fprintf(&b, "user %s;\n", local.NginxUser)
	}
	fmt.Fprintf(&b, "worker_processes %s;\npid nginx.pid;\nlock_file nginx.lock;\nerror_log %s %s;\nevents { worker_connections %d; }\nhttp {\n", processes, errFile, level, connections)
	writeHTTPStorage(&b, s, local, instance)
	b.WriteString("  map $http_upgrade $ngp_connection { default upgrade; '' close; }\n")
	if slices.ContainsFunc(s.Upstreams, func(u protocol.Upstream) bool { return u.Keepalive > 0 }) {
		b.WriteString("  map $http_upgrade $ngp_keepalive_connection { default upgrade; '' ''; }\n")
	}
	b.WriteString(`  map $http_referer $ngp_referer {
    default "";
    "~^(?<ngp_referer_url>https?://[^/?#@]+(?:/[^?#]*)?)(?=[?#]|$)" $ngp_referer_url;
  }
  map $request_uri $ngp_request_path {
    "~^(?<ngp_original_path>[^?]*)" $ngp_original_path;
  }
`)
	peer := "$remote_addr"
	if slices.ContainsFunc(s.Sites, func(site protocol.Site) bool {
		return site.Enabled && site.IPAccess != nil && site.IPAccess.SourceHeader != ""
	}) {
		peer = "$realip_remote_addr"
	}
	var protectionFields string
	if local.liveRules || slices.ContainsFunc(s.Sites, func(site protocol.Site) bool { return site.Enabled && site.Protection != nil }) {
		b.WriteString("  map $host $ngp_protection { default ''; }\n")
		protectionFields = `"protection":"$ngp_protection",`
		if slices.ContainsFunc(s.Sites, func(site protocol.Site) bool {
			return site.Enabled && site.Protection != nil && site.Protection.Rate != nil
		}) {
			protectionFields += `"rateStatus":"$limit_req_status",`
		}
	}
	fmt.Fprintf(&b, `  map $host $ngp_blocked_by { default ""; }
  map $host $ngp_upstream_id { default ""; }
  log_format ngp escape=json
    '{"time":"$time_iso8601","kind":"access","siteId":"$ngp_site","host":"$host","method":"$request_method","path":"$ngp_request_path",'
    '"scheme":"$scheme","authority":"$http_host","client":"$remote_addr","peer":"%s","httpProtocol":"$server_protocol",'
    '%s"requestId":"$request_id","status":$status,"blockedBy":"$ngp_blocked_by","upstreamId":"$ngp_upstream_id","upstream":"$upstream_addr","seconds":$request_time,"bytes":$bytes_sent,"revision":%d,'
    '"headers":{"User-Agent":"$http_user_agent","Referer":"$ngp_referer","Origin":"$http_origin","Content-Type":"$http_content_type",'
    '"CF-Connecting-IP":"$http_cf_connecting_ip","X-Forwarded-For":"$http_x_forwarded_for","X-Real-IP":"$http_x_real_ip","X-Forwarded-Proto":"$http_x_forwarded_proto"}}';
`, peer, protectionFields, s.Revision)
	b.WriteString("  access_log off;\n")
	if s.LogPolicy.HTTPExtra != "" {
		if err := ValidateHTTPExtra(s.LogPolicy.HTTPExtra); err != nil {
			return "", fmt.Errorf("全局 http 片段：%w", err)
		}
		b.WriteString(s.LogPolicy.HTTPExtra)
		b.WriteByte('\n')
	}
	if err := renderIngressBundles(&b, s.Sites, local); err != nil {
		return "", err
	}
	if err := renderManagedShared(&b, s.Sites, local); err != nil {
		return "", err
	}
	if servers != nil {
		for _, site := range s.Sites {
			if site.ID == siteID {
				if err := renderIngressBundles(servers, []protocol.Site{site}, local); err != nil {
					return "", err
				}
				if err := renderManagedShared(servers, []protocol.Site{site}, local); err != nil {
					return "", err
				}
				break
			}
		}
	}
	up := map[string]protocol.Upstream{}
	for _, u := range s.Upstreams {
		if _, ok := up[u.ID]; ok {
			return "", errors.New("duplicate upstream id")
		}
		up[u.ID] = u
		if err := renderUpstream(&b, u); err != nil {
			return "", err
		}
	}
	certs := map[string]bool{}
	for _, c := range s.Certificates {
		if !identifier.MatchString(c.ID) || certs[c.ID] {
			return "", errors.New("duplicate or invalid certificate id")
		}
		certs[c.ID] = true
	}
	challenges := map[string][]protocol.Challenge{}
	for _, ch := range s.Challenges {
		if !validDomain(ch.Domain) || !identifier.MatchString(ch.Token) || !challengeValue.MatchString(ch.KeyAuthorization) {
			return "", errors.New("invalid HTTP challenge")
		}
		ch.Domain = strings.ToLower(ch.Domain)
		challenges[ch.Domain] = append(challenges[ch.Domain], ch)
	}
	policies, err := snapshotAccess(s.AccessPolicies)
	if err != nil {
		return "", err
	}
	challengeAccess := ""
	if len(policies) != 0 {
		challengeAccess = "allow all; "
	}
	var writeChallenges = func(names []string) {
		for _, name := range names {
			for _, ch := range challenges[strings.ToLower(name)] {
				fmt.Fprintf(&b, "    location = /.well-known/acme-challenge/%s { %sdefault_type text/plain; return 200 '%s'; }\n", ch.Token, challengeAccess, ch.KeyAuthorization)
			}
		}
	}
	blacklist, err := renderBlacklist(&b, s.BlockedSources, s.BlacklistExemptHosts)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "  server { listen 127.0.0.1:%d; server_name localhost; set $ngp_site '';\n    location = /revision { default_type text/plain; return 200 '%s %d'; }\n", port, instance, s.Revision)
	if stub {
		b.WriteString("    location = /status { stub_status; }\n")
	}
	b.WriteString("    location / { return 404; }\n  }\n")
	endpoint := map[string]bool{}
	ports := map[int]bool{}
	defaultHTTP := map[int]bool{}
	defaultHTTPS := map[int]bool{} // HTTPS port to whether its default also listens on IPv6.
	covered := map[string]bool{}
	coveredV6 := map[string]bool{}
	dualDomains := map[string]bool{}
	for domain, tokens := range challenges {
		for _, ch := range tokens {
			if ch.IPv6 {
				if local.ipv6() == "" {
					return "", errors.New("this Worker needs a local IPv6 address for HTTP-01")
				}
				dualDomains[domain] = true
			}
		}
	}
	dualPorts := map[int]bool{}
	included := map[string]bool{}
	siteIDs := map[string]bool{}
	for i, site := range s.Sites {
		if !site.Enabled {
			continue
		}
		if !identifier.MatchString(site.ID) || siteIDs[site.ID] || len(site.Domains) == 0 {
			return "", errors.New("invalid site identity or domains")
		}
		siteIDs[site.ID] = true
		if site.MaxBodyMiB < -1 || site.MaxBodyMiB > 1024 {
			return "", errors.New("invalid upload limit: use -1 for unlimited, 0 for the default, or 1–1024 MiB")
		}
		if site.ListensIPv6() && local.ipv6() == "" {
			return "", errors.New("this Worker needs a local IPv6 address for dual-stack sites")
		}
		if site.HTTPPort == 0 && site.HTTPSPort == 0 {
			return "", fmt.Errorf("site %s needs a listener", site.ID)
		}
		customIngress := site.LocalIngress != "" || site.ManagedIngress != nil
		if site.DefaultHTTP && (!customIngress || site.HTTPPort == 0 || defaultHTTP[site.HTTPPort]) {
			return "", errors.New("each HTTP port can have one custom ingress default")
		}
		if site.DefaultHTTP {
			defaultHTTP[site.HTTPPort] = true
		}
		// Clients connecting to a literal IP omit SNI and receive the default certificate.
		ipTLS := site.HTTPSPort != 0 && protocol.HasIPHost(site.Domains)
		tlsDefault := site.DefaultHTTPS || ipTLS
		if tlsDefault {
			if _, exists := defaultHTTPS[site.HTTPSPort]; (!customIngress && !ipTLS) || site.HTTPSPort == 0 || exists {
				return "", fmt.Errorf("HTTPS port %d can have only one default server, including IP HTTPS", site.HTTPSPort)
			}
			defaultHTTPS[site.HTTPSPort] = site.IPv6
		}
		if customIngress && (site.RedirectHTTPS || site.HSTS) {
			return "", errors.New("custom ingress manages its own redirect and HSTS policy")
		}
		if site.HSTS && site.HTTPSPort == 0 {
			return "", errors.New("HSTS requires a TLS listener")
		}
		if site.RedirectHTTPSStatus != 0 && site.RedirectHTTPSStatus != 301 && site.RedirectHTTPSStatus != 308 {
			return "", errors.New("HTTPS redirect status must be 301 or 308")
		}
		if site.HTTP2 && site.HTTPSPort == 0 {
			return "", errors.New("HTTP/2 requires a TLS listener")
		}
		if site.RedirectHTTPS && (site.HTTPPort == 0 || site.HTTPSPort == 0) {
			return "", errors.New("HTTPS redirect requires both listeners")
		}
		for _, d := range site.Domains {
			if !validDomain(d) {
				return "", fmt.Errorf("invalid domain %q", d)
			}
			if site.ListensIPv6() {
				dualDomains[strings.ToLower(d)] = true
			}
		}
		names := make([]string, 0, len(site.Domains))
		for _, domain := range site.Domains {
			names = append(names, nginxHost(domain))
		}
		serverNames := strings.Join(names, " ")
		if len(site.ServerNamePatterns) > 0 {
			if !customIngress || len(site.ServerNamePatterns) > 32 {
				return "", errors.New("custom ingress can have at most 32 regular-expression server names")
			}
			for _, pattern := range site.ServerNamePatterns {
				// Keep this one unquoted Nginx token. Only a final end anchor may use
				// '$', and a trailing backslash would consume the directive delimiter.
				if len(pattern) > 256 || !serverNamePattern.MatchString(pattern) || strings.HasSuffix(pattern, `\`) {
					return "", fmt.Errorf("invalid regular-expression server name %q", pattern)
				}
			}
			serverNames += " " + strings.Join(site.ServerNamePatterns, " ")
		}
		httpDomainGuard, tlsDomainGuard, err := renderDomainState(&b, site, i, challenges)
		if err != nil {
			return "", err
		}
		definitions, protection, err := protectionConfig(site, revisionDir, challenges, included)
		if err != nil {
			return "", err
		}
		b.WriteString(definitions)
		if servers != nil && siteID == site.ID {
			// A standalone service preview needs even the geo definitions shared with earlier sites.
			preview, _, _ := protectionConfig(site, revisionDir, challenges, map[string]bool{})
			servers.WriteString(preview)
		}
		httpBlacklist, tlsBlacklist := blacklist.guards(&b, site, i, challenges)
		realIP := site.IPAccess
		if local.liveRules {
			site.IPAccess = nil
		}
		ipAccess, err := NormalizeIPAccess(site.IPAccess)
		if err != nil {
			return "", err
		}
		policy := policies[site.AccessPolicyID]
		if policy != nil && ipAccess != nil {
			return "", fmt.Errorf("site %s has both independent and reusable IP rules", site.ID)
		}
		for _, id := range site.AccessPolicyIDs() {
			if policies[id] == nil {
				return "", fmt.Errorf("unknown access policy %q in site %s", id, site.ID)
			}
		}
		var httpGuard, tlsGuard, returnGuard string
		legacyGuard := ipAccess != nil && len(site.AccessPolicyIDs()) == 0
		if legacyGuard {
			httpGuard = renderIPAccess(&b, ipAccess, i, site.Domains, challenges)
			tlsGuard = fmt.Sprintf("$ngp_ip_blocked_%d", i)
		} else {
			if ipAccess != nil {
				policy = ipAccess
			}
			// Redirects and synthetic 404s run in the rewrite phase, before access checks.
			if policy != nil && (site.RedirectHTTPS || !slices.ContainsFunc(site.Routes, func(r protocol.Route) bool {
				return r.Path == "/" && r.Match != "exact"
			})) {
				returnGuard = renderIPAccess(&b, policy, i, nil, nil)
			}
		}
		for _, tlsPort := range []bool{false, true} {
			p := site.HTTPPort
			v6 := site.HTTPListenIPv6()
			if tlsPort {
				p = site.HTTPSPort
				v6 = site.IPv6
			}
			if p == 0 {
				continue
			}
			if !checkPort(p) || p == port {
				return "", fmt.Errorf("invalid or reserved listen port %d", p)
			}
			if old, ok := ports[p]; ok && old != tlsPort {
				return "", fmt.Errorf("HTTP and HTTPS share port %d", p)
			}
			ports[p] = tlsPort
			dualPorts[p] = dualPorts[p] || v6
			for _, d := range site.Domains {
				k := fmt.Sprintf("%d/%s", p, strings.ToLower(d))
				if endpoint[k] {
					return "", fmt.Errorf("duplicate virtual host %s", k)
				}
				endpoint[k] = true
				if p == 80 && !tlsPort {
					covered[strings.ToLower(d)] = true
					coveredV6[strings.ToLower(d)] = v6
				}
			}
			options := ""
			if tlsPort {
				if !certs[site.CertificateID] {
					return "", fmt.Errorf("site %s has no certificate", site.ID)
				}
				options = " ssl"
				if tlsDefault {
					options += " default_server"
				}
			} else if site.DefaultHTTP {
				options = " default_server"
			}
			serverStart := b.Len()
			fmt.Fprintf(&b, "  server {\n    %s\n    server_name %s;\n    set $ngp_site '%s';\n", local.listeners(p, true, v6, options), serverNames, site.ID)
			guard := httpDomainGuard
			if tlsPort {
				guard = tlsDomainGuard
			}
			if guard != "" {
				fmt.Fprintf(&b, "    if (%s) { return 404; }\n", guard)
			}
			if local.liveRules && realIP != nil {
				renderRealIP(&b, realIP)
			} else if ipAccess != nil {
				renderRealIP(&b, ipAccess)
			}
			guards := httpBlacklist
			if tlsPort {
				guards = tlsBlacklist
			}
			for _, blocked := range guards {
				fmt.Fprintf(&b, "    if (%s) { set $ngp_blocked_by %s; return 403; }\n", blocked, blocked)
			}
			if legacyGuard {
				guard := httpGuard
				if tlsPort {
					guard = tlsGuard
				}
				fmt.Fprintf(&b, "    if (%s) { return 403; }\n", guard)
			} else {
				writeAccessRules(&b, policy, "    ")
			}
			b.WriteString(protection)
			if site.MaxBodyMiB == -1 {
				b.WriteString("    client_max_body_size 0;\n")
			} else if site.MaxBodyMiB > 0 {
				fmt.Fprintf(&b, "    client_max_body_size %dm;\n", site.MaxBodyMiB)
			}
			if s.LogPolicy.Enabled {
				fmt.Fprintf(&b, "    access_log %s ngp;\n", accessFile)
			}
			if tlsPort {
				if site.HSTS {
					b.WriteString("    " + hstsHeader + "\n")
				}
				if site.HTTP2 {
					b.WriteString("    http2 on;\n")
				}
				base := filepath.Join(revisionDir, site.CertificateID)
				c, _ := nginxPath(base + ".crt")
				k, _ := nginxPath(base + ".key")
				fmt.Fprintf(&b, "    ssl_certificate %s;\n    ssl_certificate_key %s;\n", c, k)
			}
			if !tlsPort {
				writeChallenges(site.Domains)
			}
			if site.ManagedIngress != nil {
				source := site.ManagedIngress.HTTP
				if tlsPort {
					source = site.ManagedIngress.HTTPS
				}
				config, _, err := checkedIngress(source, "server", local)
				if err != nil {
					return "", fmt.Errorf("site %s: %w", site.Name, err)
				}
				fmt.Fprintf(&b, "%s\n", config)
			} else if site.LocalIngress != "" {
				bundle, name, _ := ingressProfile(site.LocalIngress)
				suffix := "-http"
				if tlsPort {
					suffix = "-https"
				}
				path, err := local.ingressFile(bundle, name+suffix)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&b, "    include %s;\n", path)
			} else if !tlsPort && site.RedirectHTTPS {
				suffix := ""
				if site.HTTPSPort != 443 {
					suffix = fmt.Sprintf(":%d", site.HTTPSPort)
				}
				status := site.RedirectHTTPSStatus
				if status == 0 {
					status = 308
				}
				b.WriteString("    location / { ")
				if returnGuard != "" {
					fmt.Fprintf(&b, "if (%s) { return 403; } ", returnGuard)
				}
				fmt.Fprintf(&b, "return %d https://$host%s$request_uri; }\n", status, suffix)
			} else {
				root := false
				paths := map[[2]string]bool{}
				for routeIndex, r := range site.Routes {
					match := r.Match
					if match == "" {
						match = "prefix"
					}
					key := [2]string{match, r.Path}
					if paths[key] {
						return "", fmt.Errorf("duplicate path %s", r.Path)
					}
					paths[key] = true
					if r.Path == "/" && match == "prefix" {
						root = true
					}
					if err := routeBlock(&b, r, up, routeIndex, routePolicy{revisionDir: revisionDir, hsts: site.HSTS, tls: tlsPort, revision: s.Revision, access: policies[r.AccessPolicyID]}); err != nil {
						return "", fmt.Errorf("site %s: %w", site.ID, err)
					}
				}
				if !root {
					b.WriteString("    location / { ")
					if returnGuard != "" {
						fmt.Fprintf(&b, "if (%s) { return 403; } ", returnGuard)
					}
					b.WriteString("return 404; }\n")
				}
			}
			b.WriteString("  }\n")
			if servers != nil && site.ID == siteID {
				servers.WriteString(b.String()[serverStart:])
			}
		}
	}
	names := make([]string, 0, len(challenges))
	for d := range challenges {
		names = append(names, d)
	}
	sort.Strings(names)
	for _, d := range names {
		v4 := !covered[d] && !protocol.HostIP(d).Is6()
		v6 := dualDomains[d] || local.IPv6 != ""
		// An IPv4-only vhost may already answer the challenge on port 80.
		// Add a separate challenge-only IPv6 vhost without exposing its routes.
		v6 = v6 && !coveredV6[d]
		if !v4 && !v6 {
			continue
		}
		if ports[80] || port == 80 {
			return "", errors.New("HTTP-01 needs cleartext port 80")
		}
		ports[80] = false
		dualPorts[80] = dualPorts[80] || v6
		fmt.Fprintf(&b, "  server { %sserver_name %s; set $ngp_site '';\n", local.listeners(80, v4, v6, ""), nginxHost(d))
		writeChallenges([]string{d})
		b.WriteString("    location / { return 404; }\n  }\n")
	}
	ps := make([]int, 0, len(ports))
	for p := range ports {
		ps = append(ps, p)
	}
	sort.Ints(ps)
	for _, p := range ps {
		if ports[p] {
			defaultV6, customDefault := defaultHTTPS[p]
			if v4, v6 := !customDefault, dualPorts[p] && !defaultV6; v4 || v6 {
				fmt.Fprintf(&b, "  server { %sssl_reject_handshake on; set $ngp_site ''; return 404; }\n", local.listeners(p, v4, v6, " ssl default_server"))
			}
		} else if !defaultHTTP[p] {
			fmt.Fprintf(&b, "  server { %sset $ngp_site ''; return 404; }\n", local.listeners(p, true, dualPorts[p], " default_server"))
		}
	}
	b.WriteString("}\n")
	if err := renderStreams(&b, s.Streams, local, port, ports, dualPorts); err != nil {
		return "", err
	}
	return b.String(), nil
}
func writeSnapshot(s protocol.Snapshot, dir string, port int, instance string, stub bool, local localConfig) error {
	conf, err := render(s, dir, port, instance, stub, local)
	if err != nil {
		return err
	}
	if err := writeOriginCAs(s, dir); err != nil {
		return err
	}
	for _, c := range s.Certificates {
		if _, err := tls.X509KeyPair([]byte(c.ChainPEM), []byte(c.KeyPEM)); err != nil {
			return fmt.Errorf("certificate %s: %w", c.ID, err)
		}
		if err := atomicWrite(filepath.Join(dir, c.ID+".crt"), []byte(c.ChainPEM), 0600); err != nil {
			return err
		}
		if err := atomicWrite(filepath.Join(dir, c.ID+".key"), []byte(c.KeyPEM), 0600); err != nil {
			return err
		}
	}
	return atomicWrite(filepath.Join(dir, "nginx.conf"), []byte(conf), 0600)
}
