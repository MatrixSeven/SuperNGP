package worker

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"path/filepath"
	"regexp"
	"strings"

	"super-ngp/internal/protocol"
)

var networkDigest = regexp.MustCompile("^[a-f0-9]{64}$")
var headerName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,42}$")

// HTTP-level maps are shared by the two listeners. Only matching requests
// allocate a rate-limit key. The zone name is stable across unrelated edits.
func protectionConfig(site protocol.Site, dir string, challenges map[string][]protocol.Challenge, included map[string]bool) (string, string, error) {
	p := site.Protection
	if p == nil {
		return "", "", nil
	}
	if len(p.Lists) > 16 || len(p.Blocks) > 32 {
		return "", "", errors.New("每个服务最多启用 16 个 IP 数据集、32 条请求规则")
	}
	var http, server strings.Builder
	// Use a safe Nginx variable even for user-imported IDs containing '-'.
	prefix := fmt.Sprintf("$ngp_g_%x", sha256.Sum256([]byte(site.ID)))[:23]
	exceptions := ""
	for _, host := range site.Domains {
		for _, ch := range challenges[strings.ToLower(host)] {
			exceptions += " ~^http:" + regexp.QuoteMeta(ch.Domain) + ":/[.]well-known/acme-challenge/" + ch.Token + "$ 0;"
		}
	}
	if rate := p.Rate; rate != nil {
		path := rate.Prefix
		if path == "" {
			path = "/"
		}
		if !pathPattern.MatchString(path) || len(path) > 256 || rate.RPS < 1 || rate.RPS > 100000 || rate.Burst < 0 || rate.Burst > 100000 {
			return "", "", errors.New("限流需填写有效路径前缀，频率 1–100000 次/秒，突发量 0–100000")
		}
		zone := "rate_" + site.ID
		fmt.Fprintf(&http, "  map $uri %s_key { default ''; ~^%s $binary_remote_addr; }\n  limit_req_zone %s_key zone=%s:1m rate=%dr/s;\n", prefix, regexp.QuoteMeta(path), prefix, zone, rate.RPS)
		fmt.Fprintf(&server, "    limit_req zone=%s", zone)
		if rate.Burst > 0 {
			fmt.Fprintf(&server, " burst=%d nodelay", rate.Burst)
		}
		server.WriteString(";\n    limit_req_status 429;\n")
		if rate.Observe {
			server.WriteString("    limit_req_dry_run on;\n")
		}
	}
	block := func(variable, reason string, status int) {
		if exceptions != "" {
			checked := prefix + "_" + reason + "_check"
			fmt.Fprintf(&http, "  map $scheme:$host:$uri %s { default %s;%s }\n", checked, variable, exceptions)
			variable = checked
		}
		fmt.Fprintf(&server, "    if (%s) { set $ngp_protection %s; return %d; }\n", variable, reason, status)
	}
	for i, ref := range p.Lists {
		if !identifier.MatchString(ref.ID) || !networkDigest.MatchString(ref.Digest) {
			return "", "", errors.New("IP 数据集版本无效")
		}
		key := "$ngp_geo_" + ref.Digest[:24]
		if !included[key] {
			included[key] = true
			file, err := nginxPath(filepath.Join(dir, ref.Digest+".geo"))
			if err != nil {
				return "", "", err
			}
			fmt.Fprintf(&http, "  geo %s { default 0; include %s; }\n", key, file)
		}
		status := 403
		if ref.Drop {
			status = 444
		}
		block(key, fmt.Sprintf("list_%d", i+1), status)
	}
	for i, rule := range p.Blocks {
		source := "$http_user_agent"
		op := "~*"
		switch rule.Field {
		case "ua":
		case "path":
			source = "$uri"
			op = "~"
		case "header":
			if !headerName.MatchString(rule.Header) {
				return "", "", errors.New("请求头名称无效")
			}
			source = "$http_" + strings.ReplaceAll(strings.ToLower(rule.Header), "-", "_")
		default:
			return "", "", errors.New("请选择 UA、路径或请求头")
		}
		if strings.TrimSpace(rule.Value) == "" || len(rule.Value) > 256 || strings.ContainsAny(rule.Value, "\x00\n\r") {
			return "", "", errors.New("匹配内容应为 1–256 字节的单行文字")
		}
		expr := regexp.QuoteMeta(rule.Value)
		switch rule.Match {
		case "equals":
			expr = "^" + expr + "$"
		case "prefix":
			expr = "^" + expr
		case "contains":
		default:
			return "", "", errors.New("不支持该匹配方式")
		}
		variable := fmt.Sprintf("%s_%d", prefix, i)
		expr = strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(expr)
		fmt.Fprintf(&http, "  map %s %s { default 0; \"%s%s\" 1; }\n", source, variable, op, expr)
		block(variable, fmt.Sprintf("%s_%d", rule.Field, i+1), 403)
	}
	if m := p.Maintenance; m != nil {
		msg := strings.TrimSpace(m.Message)
		if msg == "" {
			msg = "服务维护中，请稍后重试。"
		}
		if len(msg) > 512 || strings.ContainsAny(msg, "\r\n\x00") || len(m.Except) > 16 {
			return "", "", errors.New("维护提示最多 512 字节的单行文字，例外路径最多 16 个")
		}
		fmt.Fprintf(&http, "  map $scheme:$host:$uri %s_maintenance { default 1;%s", prefix, exceptions)
		for _, path := range m.Except {
			if path == "/" || len(path) > 256 || !pathPattern.MatchString(path) {
				return "", "", errors.New("维护例外请填写 / 开头的路径前缀，不能为根路径")
			}
			fmt.Fprintf(&http, " ~^https?:[^/]+:%s 0;", regexp.QuoteMeta(path))
		}
		http.WriteString(" }\n")
		msg = strings.NewReplacer("$", "&#36;", "\\", "&#92;").Replace(html.EscapeString(msg))
		fmt.Fprintf(&server, "    error_page 599 = @ngp_maintenance;\n    if (%s_maintenance) { return 599; }\n    location @ngp_maintenance { default_type text/html; add_header Cache-Control no-store always; return 503 '<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width\"><title>服务维护中</title><main style=\"text-align:center;margin:20vh auto;font:18px sans-serif;color:#164e49\"><h1>服务维护中</h1><p>%s</p></main>'; }\n", prefix, msg)
	}
	return http.String(), server.String(), nil
}
