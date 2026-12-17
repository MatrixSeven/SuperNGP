package master

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

func geoIPHTTPS(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(raw) > 4096 {
		return nil, errors.New("请填写公开的 HTTPS 下载链接")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicGeoIP(ip.Unmap()) {
		return nil, errors.New("下载地址须为公网地址")
	}
	return u, nil
}

func geoIPDownloadURL(settings geoIPSettings) (*url.URL, error) {
	u, err := geoIPHTTPS(settings.SourceURL)
	if err != nil || settings.ProxyPrefix == "" {
		return u, err
	}
	proxy, err := geoIPHTTPS(settings.ProxyPrefix)
	if err != nil || proxy.RawQuery != "" || proxy.ForceQuery {
		return nil, errors.New("加速前缀须为公开的 HTTPS 地址，可以包含路径")
	}
	return geoIPHTTPS(settings.ProxyPrefix + "/" + settings.SourceURL)
}

var geoIPReserved = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func publicGeoIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, block := range geoIPReserved {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

func lookupGeoIPSource(ctx context.Context, host string) ([]netip.Addr, error) {
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, errors.New("下载地址解析失败")
	}
	var public []netip.Addr
	for _, ip := range addresses {
		if ip = ip.Unmap(); publicGeoIP(ip) {
			public = append(public, ip)
		}
	}
	if len(public) == 0 {
		return nil, errors.New("下载地址须解析到公网地址")
	}
	return public, nil
}

func dialGeoIPSource(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := lookupGeoIPSource(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("无法连接下载地址")
}

type geoIPDownloadProgress struct {
	io.Reader
	store      *geoIPStore
	downloaded int64
}

func (p *geoIPDownloadProgress) Read(data []byte) (int, error) {
	n, err := p.Reader.Read(data)
	p.downloaded += int64(n)
	if n == 0 || p.downloaded>>18 != (p.downloaded-int64(n))>>18 {
		p.store.mu.Lock()
		p.store.status.Downloaded = p.downloaded
		p.store.mu.Unlock()
	}
	return n, err
}

func (s *Server) updateGeoIP(settings geoIPSettings) error {
	ctx, cancel := context.WithTimeout(s.ctx, 7*time.Minute)
	defer cancel()
	target, err := geoIPDownloadURL(settings)
	if err != nil {
		return err
	}
	if settings.ProxyPrefix != "" {
		source, _ := geoIPHTTPS(settings.SourceURL)
		if _, err = lookupGeoIPSource(ctx, source.Hostname()); err != nil {
			return err
		}
	}
	resp, err := networkDownload(ctx, target.String())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > geoIPMaxBytes {
		return errors.New("地理位置库超过 192 MiB")
	}
	g := &s.geoIP
	g.mu.Lock()
	g.status.Total = max(0, resp.ContentLength)
	g.mu.Unlock()
	progress := &geoIPDownloadProgress{Reader: io.LimitReader(resp.Body, geoIPMaxBytes+1), store: g}
	return s.readGeoIP(progress)
}

func networkDownload(ctx context.Context, raw string) (*http.Response, error) {
	target, err := geoIPHTTPS(raw)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		DialContext: dialGeoIPSource, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true,
		ResponseHeaderTimeout: 20 * time.Second, MaxResponseHeaderBytes: 1 << 20,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 || req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("下载重定向无效")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("下载地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("下载失败：%v", ue.Err)
		}
		return nil, errors.New("无法连接下载地址")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("下载地址返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (s *Server) readGeoIP(progress *geoIPDownloadProgress) error {
	g := &s.geoIP
	body := bufio.NewReader(progress)
	var stream io.Reader = body
	if head, _ := body.Peek(2); len(head) == 2 && head[0] == 0x1f && head[1] == 0x8b {
		gz, err := gzip.NewReader(body)
		if err != nil {
			return errors.New("无法解压数据库")
		}
		defer gz.Close()
		stream = gz
	}
	f, err := os.CreateTemp(s.opts.DataDir, ".geoip-*.mmdb")
	if err != nil {
		return fmt.Errorf("创建地理位置库失败：%w", err)
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(stream, geoIPMaxBytes+1))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("保存地理位置库失败：%w", err)
	}
	if n > geoIPMaxBytes || progress.downloaded > geoIPMaxBytes {
		return errors.New("地理位置库超过 192 MiB")
	}
	g.mu.Lock()
	g.status.Downloaded, g.status.Phase = progress.downloaded, "verifying"
	g.mu.Unlock()
	return s.installGeoIP(f.Name())
}

func openGeoIP(path string) (*maxminddb.Reader, *geoIPDataset, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() == 0 || stat.Size() > geoIPMaxBytes {
		return nil, nil, errors.New("数据库文件大小无效")
	}
	var db *maxminddb.Reader
	if runtime.GOOS == "windows" {
		// Windows cannot replace a memory-mapped destination during a manual update.
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		db, err = maxminddb.OpenBytes(data)
		if err != nil {
			return nil, nil, err
		}
	} else if db, err = maxminddb.Open(path); err != nil {
		return nil, nil, err
	}
	kind := strings.ToLower(db.Metadata.DatabaseType)
	if !strings.Contains(kind, "city") && !strings.Contains(kind, "country") {
		_ = db.Close()
		return nil, nil, errors.New("需要 City 或 Country 类型的 MMDB 数据库")
	}
	return db, &geoIPDataset{Type: db.Metadata.DatabaseType, BuiltAt: db.Metadata.BuildTime(), UpdatedAt: stat.ModTime(), Size: stat.Size()}, nil
}

func (s *Server) installGeoIP(stage string) error {
	db, info, err := openGeoIP(stage)
	if err != nil {
		return fmt.Errorf("地理位置库格式无效：%w", err)
	}
	if err := db.Verify(); err != nil {
		_ = db.Close()
		return errors.New("地理位置库校验失败")
	}
	if err := os.Rename(stage, s.geoIPPath()); err != nil {
		_ = db.Close()
		return fmt.Errorf("替换地理位置库失败：%w", err)
	}
	g := &s.geoIP
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reader != nil {
		_ = g.reader.Close()
	}
	g.reader, g.status.Dataset = db, info
	return nil
}
