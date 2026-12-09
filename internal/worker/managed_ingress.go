package worker

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"super-ngp/internal/protocol"
)

const managedIngressLimit = 64 << 10

func ValidateHTTPExtra(text string) error {
	_, _, err := checkedIngress(text, "http", localConfig{})
	return err
}

// Listener, TLS keys, local includes and write paths remain under Worker control.
var managedHTTPDirectives = strings.Fields(`
	client_body_buffer_size client_body_timeout client_header_buffer_size client_max_body_size default_type gzip
	keepalive_timeout proxy_connect_timeout proxy_http_version
	proxy_read_timeout proxy_send_timeout proxy_set_header real_ip_header real_ip_recursive sendfile
	server_names_hash_bucket_size server_tokens set_real_ip_from ssl_prefer_server_ciphers tcp_nodelay
	tcp_nopush log_format proxy_cache_path types_hash_max_size underscores_in_headers
`)

var managedServerDirectives = strings.Fields(`
	access_log add_header alias allow auth_basic auth_request client_body_buffer_size client_body_timeout
	client_header_buffer_size client_max_body_size default_type deny
	error_log error_page expires gzip gzip_buffers gzip_comp_level gzip_disable gzip_min_length gzip_proxied gzip_static
	gzip_http_version gzip_types gzip_vary grpc_pass grpc_read_timeout grpc_set_header http2 if_modified_since index
	port_in_redirect proxy_buffering proxy_buffers proxy_buffer_size
	proxy_cache proxy_cache_bypass proxy_cache_key proxy_cache_use_stale proxy_cache_valid proxy_connect_timeout
	proxy_hide_header proxy_http_version proxy_ignore_headers proxy_no_cache proxy_pass proxy_read_timeout
	proxy_request_buffering proxy_send_timeout proxy_set_header return rewrite root sendfile set ssl_ciphers ssl_prefer_server_ciphers
	ssl_protocols ssl_session_cache ssl_session_tickets ssl_session_timeout try_files underscores_in_headers
`)

type ingressToken struct {
	value      string
	start, end int
	line       int
}

type ingressSyntax struct {
	text          string
	next, line    int
	roots         []staticMount
	logs          []ingressToken
	os            string
	static        bool
	proxy         bool
	challenge     bool
	exactLocation bool
}

// RouteKinds includes managed proxy locations and static roots. The ACME
// challenge webroot does not turn an HTTP redirect into a static site.
func RouteKinds(site protocol.Site) []string {
	var static, proxy bool
	if site.ManagedIngress != nil {
		for _, body := range []string{site.ManagedIngress.HTTP, site.ManagedIngress.HTTPS} {
			p := ingressSyntax{text: body, line: 1}
			_ = p.block("server", 0)
			static, proxy = static || p.static, proxy || p.proxy
		}
	} else {
		for _, route := range site.Routes {
			static = static || route.Type == "static"
			proxy = proxy || route.Type != "static"
		}
	}
	kinds := make([]string, 0, 2)
	if static {
		kinds = append(kinds, "static")
	}
	if proxy {
		kinds = append(kinds, "proxy")
	}
	return kinds
}

func (p *ingressSyntax) token() (ingressToken, error) {
	s := p.text
	for p.next < len(s) {
		c := s[p.next]
		switch c {
		case '#':
			for p.next < len(s) && s[p.next] != '\n' {
				p.next++
			}
		case ' ', '\t', '\r', '\n':
			p.next++
			if c == '\n' {
				p.line++
			}
		default:
			return p.word()
		}
	}
	return ingressToken{line: p.line}, nil
}

func (p *ingressSyntax) word() (ingressToken, error) {
	start, line := p.next, p.line
	s := p.text
	var quote byte
	for p.next < len(s) {
		c := s[p.next]
		if quote == 0 && strings.ContainsRune(";{} \t\r\n", rune(c)) {
			if p.next == start {
				p.next++
			}
			break
		}
		p.next++
		switch {
		case c == '\\' && p.next < len(s):
			if s[p.next] == '\n' {
				p.line++
			}
			p.next++
		case quote != 0 && quote == c:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case c == '\n':
			p.line++
		}
	}
	if quote != 0 {
		return ingressToken{}, fmt.Errorf("第 %d 行的引号未闭合", line)
	}
	return ingressToken{s[start:p.next], start, p.next, line}, nil
}

func (p *ingressSyntax) block(scope string, depth int) error {
	if depth > 8 {
		return errors.New("配置块嵌套过深")
	}
	for {
		name, err := p.token()
		if err != nil {
			return err
		}
		if name.value == "" && depth == 0 || name.value == "}" && depth > 0 {
			return nil
		}
		if name.value == "" || strings.Contains(";{}", name.value) {
			return fmt.Errorf("第 %d 行的指令或配置块不完整", name.line)
		}
		if err := p.directive(name, scope, depth); err != nil {
			return fmt.Errorf("第 %d 行 %s：%w", name.line, name.value, err)
		}
	}
}

func (p *ingressSyntax) directive(name ingressToken, scope string, depth int) error {
	var args []ingressToken
	for {
		arg, err := p.token()
		if err != nil {
			return err
		}
		switch arg.value {
		case "{":
			if name.value == "types" && len(args) == 0 && (scope == "http" || scope == "server" || scope == "location") {
				return p.block("types", depth+1)
			}
			if scope == "http" && name.value == "map" {
				return p.block(name.value, depth+1)
			}
			if scope == "http" && name.value == "upstream" && len(args) == 1 && identifier.MatchString(args[0].value) {
				return p.block("upstream", depth+1)
			}
			if (scope == "server" || scope == "location") && (name.value == "location" || name.value == "if") {
				previous, previousExact := p.challenge, p.exactLocation
				if name.value == "location" && len(args) != 0 {
					path := strings.Trim(args[len(args)-1].value, "'\"")
					p.challenge = previous || strings.HasPrefix(path, "/.well-known/acme-challenge")
					p.exactLocation = len(args) == 2 && args[0].value == "="
				}
				err := p.block(name.value, depth+1)
				p.challenge, p.exactLocation = previous, previousExact
				return err
			}
			return errors.New("此指令不能在这里打开配置块")
		case "", "}":
			return errors.New("缺少分号")
		case ";":
			return p.statement(name.value, scope, args)
		default:
			args = append(args, arg)
		}
	}
}

func (p *ingressSyntax) statement(name, scope string, args []ingressToken) error {
	if scope == "map" || scope == "types" {
		if strings.NewReplacer("\"", "", "'", "", "\\", "").Replace(name) == "include" {
			return errors.New("受管配置不能读取本地 include 文件")
		}
		return nil
	}
	if scope == "upstream" {
		if name != "server" || len(args) != 1 {
			return errors.New("受管上游仅支持 server 主机:端口")
		}
		host, rawPort, err := net.SplitHostPort(args[0].value)
		port, parseErr := strconv.Atoi(rawPort)
		if err != nil || parseErr != nil || !checkPort(port) || net.ParseIP(host) == nil && (!validDomain(host) || strings.Contains(host, "*")) {
			return errors.New("无效的受管上游地址")
		}
		return nil
	}
	allowed := managedServerDirectives
	if scope == "http" {
		allowed = managedHTTPDirectives
	} else if scope == "if" {
		allowed = []string{"return", "set"}
	}
	if !slices.Contains(allowed, name) {
		return errors.New("此配置片段不支持该指令")
	}
	if len(args) == 0 {
		return errors.New("缺少指令参数")
	}
	first := strings.Trim(args[0].value, "\"'")
	switch name {
	case "root", "alias":
		p.static = p.static || !p.challenge
		if len(args) != 1 || filepath.Clean(first) != first && !strings.HasSuffix(first, "/") {
			return errors.New("静态目录须为本机绝对路径")
		}
		if err := ValidateStaticPath(first, p.os); err != nil {
			return err
		}
		if _, err := nginxPath(first); err != nil {
			return err
		}
		p.roots = append(p.roots, staticMount{
			Directory: filepath.Clean(first), ExactAlias: name == "alias" && p.exactLocation, AllowMissingRoot: name == "root",
		})
	case "access_log":
		if len(args) == 2 && first == "ngp-private" {
			p.logs = append(p.logs, args[0])
		} else if len(args) != 1 || first != "off" {
			return errors.New("访问日志只支持 off 或受管的 ngp-private 日志")
		}
	case "error_log":
		if len(args) != 2 || first != "/dev/null" || args[1].value != "crit" || p.os == "windows" {
			return errors.New("错误日志路径由 Worker 管理")
		}
	case "proxy_cache_path":
		if filepath.Clean(first) != first || !strings.HasPrefix(first, "/var/cache/super-ngp-") {
			return errors.New("缓存路径须在 Worker 的缓存目录中")
		}
		if _, err := nginxPath(first); err != nil {
			return err
		}
	case "proxy_pass":
		p.proxy = p.proxy || !p.challenge
		if len(args) != 1 || strings.Contains(first, "unix:") ||
			!(strings.HasPrefix(first, "http://") || strings.HasPrefix(first, "https://") || strings.HasPrefix(first, "$")) {
			return errors.New("代理目标须为 HTTP、HTTPS 或受管变量")
		}
	case "grpc_pass":
		p.proxy = p.proxy || !p.challenge
		if len(args) != 1 || strings.Contains(first, "unix:") ||
			!(strings.HasPrefix(first, "grpc://") || strings.HasPrefix(first, "grpcs://")) {
			return errors.New("gRPC 代理目标须为 grpc:// 或 grpcs:// 地址")
		}
	case "http2":
		// Listener-level HTTP/2 belongs to the Master; legacy h2c is portable
		// only to runtimes supporting the per-server directive.
		if len(args) != 1 || first != "on" && first != "off" {
			return errors.New("http2 取值须为 on 或 off")
		}
	}
	return nil
}

func checkedIngress(text, scope string, local localConfig) (string, []staticMount, error) {
	if len(text) > managedIngressLimit || strings.ContainsRune(text, 0) {
		return "", nil, errors.New("配置须小于 64 KiB 且不含空字节")
	}
	p := ingressSyntax{text: text, os: local.OS, line: 1}
	if err := p.block(scope, 0); err != nil {
		return "", nil, err
	}
	if len(p.logs) == 0 {
		return text, p.roots, nil
	}
	log, err := local.logFile("private-access.log")
	if err != nil {
		return "", nil, err
	}
	for i := len(p.logs) - 1; i >= 0; i-- {
		token := p.logs[i]
		text = text[:token.start] + log + text[token.end:]
	}
	return text, p.roots, nil
}

func renderManagedShared(b *strings.Builder, sites []protocol.Site, local localConfig) error {
	var shared string
	for _, site := range sites {
		if !site.Enabled || site.ManagedIngress == nil {
			continue
		}
		if site.LocalIngress != "" {
			return errors.New("服务不能同时使用本地配置和受管配置")
		}
		if candidate := site.ManagedIngress.Shared; candidate != "" {
			if shared != "" && shared != candidate {
				return errors.New("Worker 上的迁入站点须使用同一份 HTTP 公共配置")
			}
			shared = candidate
		}
	}
	if shared == "" {
		return nil
	}
	for _, site := range sites {
		if site.Enabled && site.LocalIngress != "" {
			return errors.New("发布时须一并迁移该 Worker 上使用同一份公共配置的本地站点")
		}
	}
	config, _, err := checkedIngress(shared, "http", local)
	if err != nil {
		return fmt.Errorf("HTTP 公共配置：%w", err)
	}
	b.WriteString(config + "\n")
	return nil
}

func managedIngressMounts(s protocol.Snapshot, local localConfig) ([]staticMount, error) {
	var mounts []staticMount
	for _, site := range s.Sites {
		if !site.Enabled || site.ManagedIngress == nil {
			continue
		}
		for _, body := range []string{site.ManagedIngress.HTTP, site.ManagedIngress.HTTPS} {
			_, roots, err := checkedIngress(body, "server", local)
			if err != nil {
				return nil, fmt.Errorf("site %s: %w", site.Name, err)
			}
			mounts = append(mounts, roots...)
		}
	}
	return mounts, nil
}
