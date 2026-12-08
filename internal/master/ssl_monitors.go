package master

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type sslMonitorConfig struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	WarningDays int    `json:"warningDays"`
	Enabled     bool   `json:"enabled"`
}

type sslMonitor struct {
	ID string `json:"id"`
	sslMonitorConfig
	Status    string     `json:"status"`
	IssuedAt  *time.Time `json:"issuedAt,omitempty"`
	ExpiresAt time.Time  `json:"expiresAt"`
	CheckedAt time.Time  `json:"checkedAt"`
	Issuer    string     `json:"issuer"`
	LastError string     `json:"lastError,omitempty"`
	Verified  bool       `json:"verified"`
}

func (s *Server) sslMonitorRoutes() {
	s.route("POST /api/services/{id}/issue-certificate", true, s.issueSiteCertificate)
	s.route("POST /api/certificates/{id}/cancel-auto", true, s.cancelSiteTLS)
	s.route("GET /api/ssl-monitors", true, func(http.ResponseWriter, *http.Request) (any, error) {
		return list[sslMonitor](s.db, "ssl-monitor")
	})
	s.route("POST /api/ssl-monitors", true, s.saveSSLMonitor)
	s.route("POST /api/ssl-monitors/import-services", true, s.importSSLMonitors)
	s.route("POST /api/ssl-monitors/batch-delete", true, s.batchDeleteSSLMonitors)
	s.route("PUT /api/ssl-monitors/{id}", true, s.saveSSLMonitor)
	s.route("DELETE /api/ssl-monitors/{id}", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok(), remove(s.db, "ssl-monitor", r.PathValue("id"))
	})
	s.route("POST /api/ssl-monitors/{id}/check", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		monitor, err := load[sslMonitor](s.db, "ssl-monitor", r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.checkSSLMonitor(r.Context(), monitor)
	})
}

func (s *Server) batchDeleteSSLMonitors(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 {
		return nil, problem(400, "请至少选择一个 SSL 监控目标")
	}
	deleted := 0
	err := transaction(s.db, func(tx *sql.Tx) error {
		for _, id := range in.IDs {
			if id == "" {
				return problem(400, "SSL 监控目标 ID 不能为空")
			}
			if err := remove(tx, "ssl-monitor", id); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			deleted++
		}
		return nil
	})
	return map[string]int{"deleted": deleted}, err
}

func (s *Server) importSSLMonitors(_ http.ResponseWriter, _ *http.Request) (any, error) {
	result := struct {
		Added           int `json:"added"`
		Existing        int `json:"existing"`
		SkippedWildcard int `json:"skippedWildcard"`
	}{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		monitors, err := list[sslMonitor](tx, "ssl-monitor")
		if err != nil {
			return err
		}
		existing := make(map[string]bool, len(monitors))
		for _, monitor := range monitors {
			existing[net.JoinHostPort(monitor.Host, strconv.Itoa(monitor.Port))] = true
		}
		seen := map[string]bool{}
		for _, site := range sites {
			if !site.Enabled || site.HTTPSPort == 0 || len(site.NodeIDs) == 0 {
				continue
			}
			for _, host := range site.Domains {
				key := net.JoinHostPort(host, strconv.Itoa(site.HTTPSPort))
				if seen[key] {
					continue
				}
				seen[key] = true
				if strings.HasPrefix(host, "*.") {
					result.SkippedWildcard++
					continue
				}
				if existing[key] {
					result.Existing++
					continue
				}
				config := sslMonitorConfig{Host: host, Port: site.HTTPSPort, Enabled: true}
				if err := validateSSLMonitor(&config); err != nil {
					return err
				}
				monitor := sslMonitor{ID: id(), sslMonitorConfig: config, Status: "pending"}
				if err := put(tx, "ssl-monitor", monitor.ID, monitor); err != nil {
					return err
				}
				result.Added++
			}
		}
		return nil
	})
	return result, err
}

func validateSSLMonitor(config *sslMonitorConfig) error {
	config.Host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(config.Host)), ".")
	config.Name = strings.TrimSpace(config.Name)
	if config.Name == "" {
		config.Name = config.Host
	}
	if config.Port == 0 {
		config.Port = 443
	}
	if config.WarningDays == 0 {
		config.WarningDays = 30
	}
	if config.Host == "" || len(config.Name) > 128 || net.ParseIP(config.Host) == nil && !domainOK(config.Host, false) {
		return problem(400, "请输入用于 TLS 的具体主机名或 IP")
	}
	if config.Port < 1 || config.Port > 65535 || config.WarningDays < 1 || config.WarningDays > 365 {
		return problem(400, "端口或到期提前告警天数无效")
	}
	return nil
}

func (s *Server) saveSSLMonitor(_ http.ResponseWriter, r *http.Request) (any, error) {
	var config sslMonitorConfig
	if err := read(r, &config); err != nil {
		return nil, err
	}
	if err := validateSSLMonitor(&config); err != nil {
		return nil, err
	}
	monitor := sslMonitor{ID: r.PathValue("id"), sslMonitorConfig: config, Status: "pending"}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if monitor.ID == "" {
			monitor.ID = id()
		} else {
			old, err := load[sslMonitor](tx, "ssl-monitor", monitor.ID)
			if err != nil {
				return err
			}
			if old.Host == config.Host && old.Port == config.Port {
				monitor = old
				monitor.sslMonitorConfig = config
				if !monitor.ExpiresAt.IsZero() {
					monitor.Status = sslStatus(monitor, time.Now())
				}
			}
		}
		return put(tx, "ssl-monitor", monitor.ID, monitor)
	})
	return monitor, err
}

func sslStatus(monitor sslMonitor, now time.Time) string {
	if !monitor.ExpiresAt.After(now) {
		return "expired"
	}
	if monitor.ExpiresAt.Sub(now) <= time.Duration(monitor.WarningDays)*24*time.Hour {
		return "expiring"
	}
	if !monitor.Verified {
		return "invalid"
	}
	return "ok"
}

func probeSSLMonitor(ctx context.Context, monitor *sslMonitor) {
	monitor.CheckedAt = time.Now().UTC()
	monitor.IssuedAt = nil
	monitor.ExpiresAt, monitor.Issuer, monitor.LastError, monitor.Verified = time.Time{}, "", "", false
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	// Fetch the peer chain even when it is expired. This diagnostic makes no
	// application request and checks hostname, chain and expiry below.
	dial := tls.Dialer{Config: &tls.Config{ServerName: monitor.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}}
	conn, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(monitor.Host, strconv.Itoa(monitor.Port)))
	if err != nil {
		monitor.Status, monitor.LastError = "unreachable", err.Error()
		return
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		monitor.Status, monitor.LastError = "invalid", "没有收到 TLS 证书"
		return
	}
	leaf := certs[0]
	start := leaf.NotBefore.UTC()
	monitor.IssuedAt = &start
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: monitor.Host, Intermediates: intermediates, CurrentTime: monitor.CheckedAt})
	monitor.ExpiresAt, monitor.Issuer, monitor.Verified = leaf.NotAfter, leaf.Issuer.String(), err == nil
	if err != nil {
		monitor.LastError = err.Error()
	}
	monitor.Status = sslStatus(*monitor, monitor.CheckedAt)
}

func (s *Server) checkSSLMonitor(ctx context.Context, monitor sslMonitor) (sslMonitor, error) {
	probeSSLMonitor(ctx, &monitor)
	updated := false
	err := transaction(s.db, func(tx *sql.Tx) error {
		current, err := load[sslMonitor](tx, "ssl-monitor", monitor.ID)
		if err != nil {
			return err
		}
		if current.sslMonitorConfig != monitor.sslMonitorConfig || current.CheckedAt.After(monitor.CheckedAt) {
			monitor = current
			return nil
		}
		updated = true
		return put(tx, "ssl-monitor", monitor.ID, monitor)
	})
	if err == nil && updated && monitor.Enabled {
		s.alertSSLMonitor(monitor)
	}
	return monitor, err
}

func (s *Server) alertSSLMonitor(m sslMonitor) {
	endpoint := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	if m.Status == "expired" || m.Status == "expiring" {
		kind, title := "cert_expiring", "SSL 证书即将到期"
		if m.Status == "expired" {
			kind, title = "cert_expired", "SSL 证书已过期"
		}
		s.notice("ssl:"+m.ID+":"+kind, kind, title, fmt.Sprintf("%s (%s) 到期时间 %s", m.Name, endpoint, m.ExpiresAt.Format(time.RFC3339)))
	}
	if m.Status == "invalid" || m.Status == "unreachable" || m.Status == "expiring" && !m.Verified {
		s.notice("ssl:"+m.ID+":tls_failed", "tls_failed", "SSL 探测未通过", m.Name+" ("+endpoint+") "+m.LastError)
	}
}

func (s *Server) checkSSLMonitors(ctx context.Context) {
	monitors, err := list[sslMonitor](s.db, "ssl-monitor")
	if err != nil {
		return
	}
	for _, monitor := range monitors {
		if ctx.Err() != nil {
			return
		}
		if monitor.Enabled && time.Since(monitor.CheckedAt) >= time.Hour {
			_, _ = s.checkSSLMonitor(ctx, monitor)
		}
	}
}
