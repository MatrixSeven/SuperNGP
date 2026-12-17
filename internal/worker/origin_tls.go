package worker

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"super-ngp/internal/protocol"
)

func validateOriginTLS(policy *protocol.OriginTLS, https bool) error {
	if policy == nil {
		return nil
	}
	if !https {
		return errors.New("仅 HTTPS 后端可启用回源证书校验")
	}
	if !safeHost(policy.ServerName) || protocol.HostIP(policy.ServerName).IsValid() {
		return errors.New("请填写后端证书覆盖的具体域名，不含端口、IP 或通配符")
	}
	if policy.CAPEM == "" {
		return nil
	}
	raw := strings.TrimSpace(policy.CAPEM)
	if raw == "" || len(policy.CAPEM) > 128<<10 {
		return errors.New("自定义 CA 不能为空或超过 128 KiB")
	}
	for raw != "" {
		block, rest, ok := strings.Cut(raw, "-----END CERTIFICATE-----")
		if !ok || !strings.HasPrefix(block, "-----BEGIN CERTIFICATE-----") || strings.Count(block, "-----BEGIN") != 1 {
			return errors.New("仅允许 PEM 格式的 CA 证书，不能包含私钥")
		}
		p, _ := pem.Decode([]byte(block + "-----END CERTIFICATE-----"))
		if p == nil || len(p.Headers) != 0 {
			return errors.New("自定义 CA 的 PEM 编码无效")
		}
		cert, err := x509.ParseCertificate(p.Bytes)
		if err != nil || !cert.IsCA {
			return errors.New("自定义 CA 必须是有效的 CA 证书")
		}
		raw = strings.TrimSpace(rest)
	}
	return nil
}

func originCAFile(dir string, policy *protocol.OriginTLS) string {
	name := "origin-system-ca.pem"
	if policy.CAPEM != "" {
		name = fmt.Sprintf("origin-%x.pem", sha256.Sum256([]byte(policy.CAPEM)))
	}
	return filepath.Join(dir, name)
}

// Use the same PEM trust anchors for the probe and Nginx, including when the
// Worker is on a different OS from the Master. Never accept a user file path.
func originCA(policy *protocol.OriginTLS) ([]byte, error) {
	if policy.CAPEM != "" {
		return []byte(policy.CAPEM), nil
	}
	for _, path := range []string{
		"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/ca-bundle.pem", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "/etc/ssl/cert.pem",
	} {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, errors.New("机器缺少系统 CA 证书包，请安装或填写自定义 CA")
}

func writeOriginTLS(b *strings.Builder, dir string, policy *protocol.OriginTLS) error {
	if policy == nil || !policy.DisableSNI {
		b.WriteString("      proxy_ssl_server_name on;\n")
	} else {
		b.WriteString("      proxy_ssl_server_name off;\n")
	}
	if policy == nil {
		return nil
	}
	ca, err := nginxPath(originCAFile(dir, policy))
	if err != nil {
		return err
	}
	// Different locations can point at the same implicit upstream with
	// different trust stores. Do not resume an earlier location's TLS session.
	b.WriteString("      proxy_ssl_session_reuse off;\n")
	fmt.Fprintf(b, "      proxy_ssl_name %s;\n      proxy_ssl_verify on;\n      proxy_ssl_verify_depth 4;\n      proxy_ssl_trusted_certificate %s;\n", policy.ServerName, ca)
	return nil
}

func writeOriginCAs(s protocol.Snapshot, dir string) error {
	seen := make(map[string]bool)
	write := func(policy *protocol.OriginTLS) error {
		if policy == nil {
			return nil
		}
		file := originCAFile(dir, policy)
		if seen[file] {
			return nil
		}
		data, err := originCA(policy)
		if err != nil {
			return err
		}
		seen[file] = true
		return atomicWrite(file, data, 0600)
	}
	for _, group := range s.Upstreams {
		if err := write(group.OriginTLS); err != nil {
			return err
		}
	}
	for _, site := range s.Sites {
		if site.Enabled && site.ManagedIngress == nil && site.LocalIngress == "" {
			for _, route := range site.Routes {
				if err := write(route.OriginTLS); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
