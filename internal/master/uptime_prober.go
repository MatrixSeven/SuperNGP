package master

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/miekg/dns"
	"golang.org/x/net/http/httpguts"
)

type uptimeConfig struct {
	Name           string            `json:"name"`
	Group          string            `json:"group"`
	Type           string            `json:"type"`
	URL            string            `json:"url,omitempty"`
	Method         string            `json:"method,omitempty"`
	StatusCodes    string            `json:"statusCodes,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	FollowRedirect bool              `json:"followRedirect"`
	IgnoreTLS      bool              `json:"ignoreTLS"`
	Keyword        string            `json:"keyword,omitempty"`
	KeywordAbsent  bool              `json:"keywordAbsent,omitempty"`
	Host           string            `json:"host,omitempty"`
	Port           int               `json:"port,omitempty"`
	RecordType     string            `json:"recordType,omitempty"`
	Expected       string            `json:"expected,omitempty"`
	Resolver       string            `json:"resolver,omitempty"`
	Interval       int               `json:"interval"`
	Timeout        int               `json:"timeout"`
	Retries        int               `json:"retries"`
	RetryInterval  int               `json:"retryInterval"`
	ResendMinutes  int               `json:"resendMinutes"`
	SiteID         string            `json:"siteId,omitempty"`
	Domain         string            `json:"domain,omitempty"`
	ChannelIDs     []string          `json:"channelIds"`
}

func defaultUptimeConfig() uptimeConfig {
	return uptimeConfig{Type: "http", Method: "GET", StatusCodes: "200-299", FollowRedirect: true,
		RecordType: "A", Interval: 60, Timeout: 10, Retries: 2, RetryInterval: 15}
}

func uptimeURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func uptimeHost(host string) string {
	host = strings.TrimSpace(host)
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && ip.Zone() == "" {
		return ip.String()
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func dnsResolverAddress(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if ip, err := netip.ParseAddr(strings.Trim(raw, "[]")); err == nil {
		return net.JoinHostPort(ip.String(), "53"), true
	}
	h, p, err := net.SplitHostPort(raw)
	if err != nil {
		return "", false
	}
	ip, err := netip.ParseAddr(h)
	port, portErr := strconv.Atoi(p)
	return net.JoinHostPort(ip.String(), p), err == nil && portErr == nil && port >= 1 && port <= 65535
}

func validateHeaders(headers map[string]string) bool {
	if len(headers) > 32 {
		return false
	}
	for name, value := range headers {
		if len(name) > 128 || len(value) > 2048 || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return false
		}
		switch strings.ToLower(name) {
		case "host", "connection", "proxy-authorization", "content-length", "transfer-encoding", "upgrade":
			return false
		}
	}
	return true
}

func uptimeCodes(raw string) ([][2]int, bool) {
	if len(raw) > 192 {
		return nil, false
	}
	var result [][2]int
	for _, s := range strings.Split(raw, ",") {
		left, right, ranged := strings.Cut(strings.TrimSpace(s), "-")
		lo, err := strconv.Atoi(strings.TrimSpace(left))
		if err != nil || lo < 100 || lo > 599 {
			return nil, false
		}
		hi := lo
		if ranged {
			hi, err = strconv.Atoi(strings.TrimSpace(right))
			if err != nil || hi < lo || hi > 599 {
				return nil, false
			}
		}
		result = append(result, [2]int{lo, hi})
	}
	return result, true
}

func (c *uptimeConfig) validate() error {
	c.Name, c.Group = strings.TrimSpace(c.Name), strings.TrimSpace(c.Group)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 100 || utf8.RuneCountInString(c.Group) > 60 {
		return problem(400, "请填写监控名称，名称最多 100 字符，分组最多 60 字符")
	}
	if !slices.Contains([]int{20, 30, 60, 120, 300}, c.Interval) || c.Timeout < 1 || c.Timeout > 30 || c.Timeout >= c.Interval ||
		c.Retries < 0 || c.Retries > 5 || c.RetryInterval < 1 || c.RetryInterval > 300 ||
		!slices.Contains([]int{0, 30, 60, 180}, c.ResendMinutes) {
		return problem(400, "探测间隔、超时、重试次数或重发间隔无效")
	}
	c.URL, c.Host = strings.TrimSpace(c.URL), uptimeHost(c.Host)
	c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
	c.RecordType = strings.ToUpper(strings.TrimSpace(c.RecordType))
	switch c.Type {
	case "http", "keyword":
		_, valid := uptimeURL(c.URL)
		if !valid || len(c.URL) > 2048 || !slices.Contains([]string{"GET", "HEAD", "POST"}, c.Method) ||
			!validateHeaders(c.Headers) {
			return problem(400, "HTTP URL、请求方法或请求头无效")
		}
		if _, valid := uptimeCodes(c.StatusCodes); !valid {
			return problem(400, "期望状态码格式无效，例如 200-299 或 200,301,401")
		}
		if c.Type == "keyword" && (c.Keyword == "" || len(c.Keyword) > 1024 || c.Method == "HEAD") {
			return problem(400, "关键字监控需填写关键字，并使用能读取响应体的方法")
		}
	case "tcp":
		if ip, err := netip.ParseAddr(c.Host); (err != nil || ip.Zone() != "") && !domainOK(c.Host, false) || c.Port < 1 || c.Port > 65535 {
			return problem(400, "TCP 目标主机或端口无效")
		}
	case "dns":
		if !domainOK(c.Host, false) || !slices.Contains([]string{"A", "AAAA", "CNAME", "TXT"}, c.RecordType) || len(c.Expected) > 1024 {
			return problem(400, "DNS 目标或记录类型无效")
		}
		c.Resolver = strings.TrimSpace(c.Resolver)
		if c.Resolver != "" {
			addr, ok := dnsResolverAddress(c.Resolver)
			if !ok {
				return problem(400, "DNS 解析器应填写 IP 或 IP:端口")
			}
			c.Resolver = addr
		}
	default:
		return problem(400, "未知探测类型")
	}
	return nil
}

// Errors can contain a request URL or credentials. Store a bounded, public summary.
func probeError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "请求超时"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "请求超时"
	}
	return trimUptimeMessage(err.Error())
}

func probeUptime(ctx context.Context, c uptimeConfig, transport *http.Transport, insecure *http.Transport) uptimeResult {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	defer cancel()
	begin := time.Now()
	var result uptimeResult
	var err error
	switch c.Type {
	case "http", "keyword":
		result, err = probeUptimeHTTP(ctx, c, transport, insecure)
	case "tcp":
		var conn net.Conn
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
		if err == nil {
			conn.Close()
		}
	case "dns":
		err = probeUptimeDNS(ctx, c)
	default:
		err = errors.New("未知探测类型")
	}
	if err != nil {
		result.Msg = probeError(err)
	} else {
		result.Status = beatUp
		result.LatencyMS = int(time.Since(begin).Milliseconds())
	}
	result.TS = time.Now().Unix()
	return result
}

func newUptimeTransport(ignoreTLS bool) *http.Transport {
	return &http.Transport{
		DialContext:       (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2: true, MaxIdleConns: 64, MaxIdleConnsPerHost: 4, IdleConnTimeout: 60 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: ignoreTLS},
	}
}

func probeUptimeHTTP(ctx context.Context, c uptimeConfig, transport, insecure *http.Transport) (uptimeResult, error) {
	var result uptimeResult
	req, err := http.NewRequestWithContext(ctx, c.Method, c.URL, nil)
	if err != nil {
		return result, errors.New("HTTP 请求无法创建")
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	client := http.Client{Transport: transport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if !c.FollowRedirect {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		if next.URL.Host != via[0].URL.Host || next.URL.Scheme != via[0].URL.Scheme {
			for key := range c.Headers {
				next.Header.Del(key)
			}
		}
		return nil
	}}
	if c.IgnoreTLS {
		client.Transport = insecure
	}
	resp, err := client.Do(req)
	if err != nil {
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) && len(verification.UnverifiedCertificates) > 0 {
			result.CertExpiresAt = verification.UnverifiedCertificates[0].NotAfter.Unix()
		}
		return result, err
	}
	defer resp.Body.Close()
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) != 0 {
		result.CertExpiresAt = resp.TLS.PeerCertificates[0].NotAfter.Unix()
	}
	result.Code = resp.StatusCode
	codes, _ := uptimeCodes(c.StatusCodes)
	if !slices.ContainsFunc(codes, func(r [2]int) bool { return r[0] <= result.Code && result.Code <= r[1] }) {
		return result, fmt.Errorf("期望 %s，实际 %d", c.StatusCodes, result.Code)
	}
	if c.Type == "keyword" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return result, err
		}
		if bytes.Contains(body, []byte(c.Keyword)) == c.KeywordAbsent {
			return result, errors.New("响应体关键字断言未通过")
		}
	}
	return result, nil
}

func probeUptimeDNS(ctx context.Context, c uptimeConfig) error {
	var values []string
	var err error
	if c.Resolver != "" {
		values, err = uptimeDNSExchange(ctx, c)
	} else {
		switch c.RecordType {
		case "A", "AAAA":
			family := "ip4"
			if c.RecordType == "AAAA" {
				family = "ip6"
			}
			var ips []netip.Addr
			ips, err = net.DefaultResolver.LookupNetIP(ctx, family, c.Host)
			for _, ip := range ips {
				values = append(values, ip.String())
			}
		case "CNAME":
			var target string
			target, err = net.DefaultResolver.LookupCNAME(ctx, c.Host)
			if err == nil && !strings.EqualFold(dns.Fqdn(target), dns.Fqdn(c.Host)) {
				values = []string{target}
			}
		case "TXT":
			values, err = net.DefaultResolver.LookupTXT(ctx, c.Host)
		}
	}
	if err != nil {
		return err
	}
	if len(values) == 0 {
		return errors.New("未找到指定类型的 DNS 记录")
	}
	if c.Expected != "" && !slices.ContainsFunc(values, func(value string) bool {
		if c.RecordType == "CNAME" {
			return strings.EqualFold(dns.Fqdn(value), dns.Fqdn(c.Expected))
		}
		if c.RecordType == "A" || c.RecordType == "AAAA" {
			return uptimeHost(value) == uptimeHost(c.Expected)
		}
		return strings.Contains(value, c.Expected)
	}) {
		return errors.New("DNS 结果未命中期望值")
	}
	return nil
}

func uptimeDNSExchange(ctx context.Context, c uptimeConfig) ([]string, error) {
	query := new(dns.Msg)
	query.SetQuestion(dns.Fqdn(c.Host), dns.StringToType[c.RecordType])
	client := dns.Client{Net: "udp"}
	reply, _, err := client.ExchangeContext(ctx, query, c.Resolver)
	if err == nil && reply.Truncated {
		client.Net = "tcp"
		reply, _, err = client.ExchangeContext(ctx, query, c.Resolver)
	}
	if err != nil {
		return nil, err
	}
	if reply.Rcode != dns.RcodeSuccess {
		return nil, fmt.Errorf("DNS 返回 %s", dns.RcodeToString[reply.Rcode])
	}
	var values []string
	for _, rr := range reply.Answer {
		if rr.Header().Rrtype != query.Question[0].Qtype {
			continue
		}
		switch row := rr.(type) {
		case *dns.A:
			values = append(values, row.A.String())
		case *dns.AAAA:
			values = append(values, row.AAAA.String())
		case *dns.CNAME:
			values = append(values, row.Target)
		case *dns.TXT:
			values = append(values, strings.Join(row.Txt, ""))
		}
	}
	return values, nil
}
