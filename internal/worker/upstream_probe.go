package worker

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

func probeOriginTLS(p protocol.UpstreamProbe, hostname string) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if p.OriginTLS == nil {
		// Match legacy proxy_ssl_server_name on without claiming verification.
		conf.ServerName, conf.InsecureSkipVerify = hostname, true
		if p.GroupID != "" {
			conf.ServerName = "ngp_" + p.GroupID
		}
		return conf, nil
	}
	pem, err := originCA(p.OriginTLS)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("无法加载 CA 证书包")
	}
	conf.RootCAs = roots
	conf.ServerName = p.OriginTLS.ServerName
	if p.OriginTLS.DisableSNI {
		// Go normally couples the verification name to the SNI extension.
		// Verify both chain and hostname explicitly when suppressing SNI.
		conf.ServerName, conf.InsecureSkipVerify = "", true
		conf.VerifyConnection = func(state tls.ConnectionState) error {
			intermediates := x509.NewCertPool()
			for _, cert := range state.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots: roots, DNSName: p.OriginTLS.ServerName, Intermediates: intermediates,
			})
			return err
		}
	}
	return conf, nil
}

// Never return arbitrary backend bytes or headers to the control plane.
func upstreamError(err error) string {
	var name x509.HostnameError
	var ca x509.UnknownAuthorityError
	var cert x509.CertificateInvalidError
	var network net.Error
	switch {
	case errors.As(err, &name):
		return "证书与期望域名不匹配"
	case errors.As(err, &ca):
		return "证书链不受信任"
	case errors.As(err, &cert) && cert.Reason == x509.Expired:
		return "证书已过期或尚未生效"
	case errors.As(err, &network) && network.Timeout():
		return "连接测试超时"
	default:
		return "未通过"
	}
}

func probeUpstream(parent context.Context, p protocol.UpstreamProbe) *protocol.UpstreamResult {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	out := &protocol.UpstreamResult{ID: p.ID}
	start := time.Now()
	step := func(stage, detail string, failed bool) *protocol.UpstreamResult {
		out.Steps = append(out.Steps, protocol.ProbeStep{Stage: stage, Detail: detail, Failed: failed, Millis: time.Since(start).Milliseconds()})
		start = time.Now()
		return out
	}
	target, err := routeTarget(protocol.Route{Target: p.Target}, nil)
	if err != nil || len(p.Target) > 4096 || len(p.Host) > 270 || strings.ContainsAny(p.Host, "\r\n") || p.GroupID != "" && !identifier.MatchString(p.GroupID) {
		return step("DNS", "无效的回源目标", true)
	}
	u, _ := url.Parse(target)
	if err := validateOriginTLS(p.OriginTLS, u.Scheme == "https"); err != nil {
		return step("TLS", err.Error(), true)
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil || len(ips) == 0 {
		return step("DNS", "域名解析失败", true)
	}
	ip := ips[0].Unmap()
	if !ip.IsGlobalUnicast() && !ip.IsLoopback() || ip == netip.MustParseAddr("100.100.100.200") {
		return step("DNS", "目标地址不允许探测", true)
	}
	step("DNS", ip.String(), false)
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	addr := net.JoinHostPort(ip.String(), port)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return step("TCP", upstreamError(err), true)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return step("TCP", "无法设置连接超时", true)
	}
	step("TCP", addr, false)
	if u.Scheme == "https" {
		conf, err := probeOriginTLS(p, u.Hostname())
		if err != nil {
			return step("TLS", err.Error(), true)
		}
		client := tls.Client(conn, conf)
		if err := client.HandshakeContext(ctx); err != nil {
			return step("TLS", upstreamError(err), true)
		}
		conn = client
		detail := "未启用证书校验"
		if p.OriginTLS != nil {
			detail = p.OriginTLS.ServerName + " 校验通过"
		}
		step("TLS", tls.VersionName(client.ConnectionState().Version)+" · "+detail, false)
	}
	if !p.Head {
		return out
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return step("HTTP", "无法创建 HEAD 请求", true)
	}
	if p.Host != "" {
		req.Host = p.Host
	}
	req.Close = true
	if err := req.Write(conn); err != nil {
		return step("HTTP", upstreamError(err), true)
	}
	// Use the already checked connection. Do not follow redirects or read a body.
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 32<<10)), req)
	if err != nil {
		return step("HTTP", upstreamError(err), true)
	}
	resp.Body.Close()
	return step("HTTP", fmt.Sprintf("HEAD · HTTP %d", resp.StatusCode), resp.StatusCode >= 400)
}
