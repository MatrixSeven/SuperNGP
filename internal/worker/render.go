package worker

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"super-ngp/internal/protocol"
)

var (
	identifier     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)
	domainPattern  = regexp.MustCompile(`^(?:\*\.)?(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	pathPattern    = regexp.MustCompile(`^/[a-zA-Z0-9/._~%+-]*$`)
	challengeValue = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,512}$`)
)

func nginxPath(path string) (string, error) {
	s := filepath.ToSlash(path)
	if strings.ContainsAny(s, "\x00\r\n$\"\\") {
		return "", fmt.Errorf("unsupported character in Nginx file path %q", s)
	}
	return "\"" + s + "\"", nil
}
func validDomain(s string) bool { return len(s) <= 253 && domainPattern.MatchString(s) }
func safeHost(s string) bool {
	return net.ParseIP(s) != nil || (!strings.Contains(s, "*") && validDomain(s))
}
func checkPort(p int) bool { return p > 0 && p <= 65535 }
func renderUpstream(b *strings.Builder, u protocol.Upstream) error {
	if len(u.Servers) == 0 {
		return fmt.Errorf("upstream %s has no servers", u.ID)
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("invalid upstream scheme %q", u.Scheme)
	}
	fmt.Fprintf(b, "  upstream ngp_%s {\n", u.ID)
	switch u.Algorithm {
	case "", "round_robin":
	case "least_conn", "ip_hash":
		fmt.Fprintf(b, "    %s;\n", u.Algorithm)
	default:
		return fmt.Errorf("unknown balancing algorithm %q", u.Algorithm)
	}
	for _, s := range u.Servers {
		h, p, err := net.SplitHostPort(s.Address)
		port, e := strconv.Atoi(p)
		if err != nil || e != nil || !checkPort(port) || !safeHost(h) || s.Weight < 0 || s.Weight > 65535 {
			return fmt.Errorf("invalid server for upstream %s", u.ID)
		}
		weight := s.Weight
		if weight == 0 {
			weight = 1
		}
		fmt.Fprintf(b, "    server %s weight=%d max_fails=2 fail_timeout=10s", net.JoinHostPort(h, strconv.Itoa(port)), weight)
		if s.Backup {
			if u.Algorithm == "ip_hash" {
				return errors.New("ip_hash does not support backup servers")
			}
			b.WriteString(" backup")
		}
		b.WriteString(";\n")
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

func routeBlock(b *strings.Builder, r protocol.Route, ups map[string]protocol.Upstream, routeIndex int) error {
	if !pathPattern.MatchString(r.Path) || r.TimeoutSeconds < 0 || r.TimeoutSeconds > 86400 {
		return errors.New("invalid route path or timeout")
	}
	switch r.Type {
	case "static":
		return staticBlock(b, r, routeIndex)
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
	fmt.Fprintf(b, "    location %s {\n      proxy_pass %s;\n      proxy_http_version 1.1;\n", r.Path, target)
	b.WriteString("      proxy_set_header Host $host;\n      proxy_set_header X-Real-IP $remote_addr;\n      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n      proxy_set_header X-Forwarded-Proto $scheme;\n")
	if strings.HasPrefix(target, "https://") {
		b.WriteString("      proxy_ssl_server_name on;\n")
	}
	if r.WebSocket {
		b.WriteString("      proxy_set_header Upgrade $http_upgrade;\n      proxy_set_header Connection $ngp_connection;\n")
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
	return render(s, revisionDir, port, instance, stub, "")
}
func render(s protocol.Snapshot, revisionDir string, port int, instance string, stub bool, bindIP string) (string, error) {
	if bindIP != "" && (net.ParseIP(bindIP).To4() == nil || strings.Contains(bindIP, ":")) {
		return "", errors.New("invalid IPv4 listener address")
	}
	listen := func(port int) string {
		if bindIP == "" {
			return strconv.Itoa(port)
		}
		return net.JoinHostPort(bindIP, strconv.Itoa(port))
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
	fmt.Fprintf(&b, "worker_processes 1;\npid nginx.pid;\nlock_file nginx.lock;\nerror_log logs/error.log %s;\nevents { worker_connections 1024; }\nhttp {\n", level)
	b.WriteString("  client_body_temp_path temp/client;\n  proxy_temp_path temp/proxy;\n  fastcgi_temp_path temp/fastcgi;\n  uwsgi_temp_path temp/uwsgi;\n  scgi_temp_path temp/scgi;\n")
	b.WriteString("  map $http_upgrade $ngp_connection { default upgrade; '' close; }\n")
	fmt.Fprintf(&b, `  log_format ngp escape=json '{"time":"$time_iso8601","kind":"access","siteId":"$ngp_site","host":"$host","method":"$request_method","path":"$uri","client":"$remote_addr","requestId":"$request_id","status":$status,"upstream":"$upstream_addr","seconds":$request_time,"bytes":$bytes_sent,"revision":%d}';`+"\n", s.Revision)
	b.WriteString("  access_log off;\n")
	up := map[string]protocol.Upstream{}
	for _, u := range s.Upstreams {
		if !identifier.MatchString(u.ID) {
			return "", errors.New("invalid upstream id")
		}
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
	var writeChallenges = func(names []string) {
		for _, name := range names {
			for _, ch := range challenges[strings.ToLower(name)] {
				fmt.Fprintf(&b, "    location = /.well-known/acme-challenge/%s { default_type text/plain; return 200 '%s'; }\n", ch.Token, ch.KeyAuthorization)
			}
		}
	}
	fmt.Fprintf(&b, "  server { listen 127.0.0.1:%d; server_name localhost; set $ngp_site '';\n    location = /revision { default_type text/plain; return 200 '%s %d'; }\n", port, instance, s.Revision)
	if stub {
		b.WriteString("    location = /status { stub_status; }\n")
	}
	b.WriteString("    location / { return 404; }\n  }\n")
	endpoint := map[string]bool{}
	ports := map[int]bool{}
	covered := map[string]bool{}
	siteIDs := map[string]bool{}
	for _, site := range s.Sites {
		if !site.Enabled {
			continue
		}
		if !identifier.MatchString(site.ID) || siteIDs[site.ID] || len(site.Domains) == 0 {
			return "", errors.New("invalid site identity or domains")
		}
		siteIDs[site.ID] = true
		if site.HTTPPort == 0 && site.HTTPSPort == 0 {
			return "", fmt.Errorf("site %s needs a listener", site.ID)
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
		}
		for _, tlsPort := range []bool{false, true} {
			p := site.HTTPPort
			if tlsPort {
				p = site.HTTPSPort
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
			for _, d := range site.Domains {
				k := fmt.Sprintf("%d/%s", p, strings.ToLower(d))
				if endpoint[k] {
					return "", fmt.Errorf("duplicate virtual host %s", k)
				}
				endpoint[k] = true
				if p == 80 && !tlsPort {
					covered[strings.ToLower(d)] = true
				}
			}
			fmt.Fprintf(&b, "  server {\n    listen %s", listen(p))
			if tlsPort {
				if !certs[site.CertificateID] {
					return "", fmt.Errorf("site %s has no certificate", site.ID)
				}
				b.WriteString(" ssl")
			}
			fmt.Fprintf(&b, ";\n    server_name %s;\n    set $ngp_site '%s';\n", strings.Join(site.Domains, " "), site.ID)
			if s.LogPolicy.Enabled {
				b.WriteString("    access_log logs/access.log ngp;\n")
			}
			if tlsPort {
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
			if !tlsPort && site.RedirectHTTPS {
				suffix := ""
				if site.HTTPSPort != 443 {
					suffix = fmt.Sprintf(":%d", site.HTTPSPort)
				}
				fmt.Fprintf(&b, "    location / { return 308 https://$host%s$request_uri; }\n", suffix)
			} else {
				root := false
				paths := map[string]bool{}
				for routeIndex, r := range site.Routes {
					if paths[r.Path] {
						return "", fmt.Errorf("duplicate path %s", r.Path)
					}
					paths[r.Path] = true
					if r.Path == "/" {
						root = true
					}
					if err := routeBlock(&b, r, up, routeIndex); err != nil {
						return "", fmt.Errorf("site %s: %w", site.ID, err)
					}
				}
				if !root {
					b.WriteString("    location / { return 404; }\n")
				}
			}
			b.WriteString("  }\n")
		}
	}
	names := make([]string, 0, len(challenges))
	for d := range challenges {
		if !covered[d] {
			names = append(names, d)
		}
	}
	sort.Strings(names)
	for _, d := range names {
		if ports[80] || port == 80 {
			return "", errors.New("HTTP-01 needs cleartext port 80")
		}
		ports[80] = false
		fmt.Fprintf(&b, "  server { listen %s; server_name %s; set $ngp_site '';\n", listen(80), d)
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
			fmt.Fprintf(&b, "  server { listen %s ssl default_server; ssl_reject_handshake on; set $ngp_site ''; return 404; }\n", listen(p))
		} else {
			fmt.Fprintf(&b, "  server { listen %s default_server; set $ngp_site ''; return 404; }\n", listen(p))
		}
	}
	b.WriteString("}\n")
	return b.String(), nil
}
func writeSnapshot(s protocol.Snapshot, dir string, port int, instance string, stub bool, bindIP string) error {
	conf, err := render(s, dir, port, instance, stub, bindIP)
	if err != nil {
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
