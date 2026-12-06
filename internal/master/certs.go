package master

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/certificates"
	"super-ngp/internal/protocol"
)

type certRecord struct {
	PublicProbe      bool              `json:"publicProbe"`
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Domains          []string          `json:"domains"`
	Email            string            `json:"email,omitempty"`
	Challenge        string            `json:"challenge"`
	DNSProvider      string            `json:"dnsProvider,omitempty"`
	DomainID         string            `json:"domainId,omitempty"`
	Credentials      map[string]string `json:"credentials,omitempty"`
	Staging          bool              `json:"staging"`
	Status           string            `json:"status"`
	ExpiresAt        time.Time         `json:"expiresAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
	LastAttempt      time.Time         `json:"lastAttempt"`
	LastError        string            `json:"lastError,omitempty"`
	ChainPEM         string            `json:"chainPem,omitempty"`
	KeyPEM           string            `json:"keyPem,omitempty"`
	HasCredentials   bool              `json:"hasCredentials"`
	SiteID           string            `json:"siteId,omitempty"`
	AutoPublish      string            `json:"autoPublish,omitempty"`
	AutoPublishError string            `json:"autoPublishError,omitempty"`
}

func (c certRecord) view() certRecord {
	c.HasCredentials = len(c.Credentials) > 0 || c.DomainID != ""
	c.Credentials = nil
	c.KeyPEM = ""
	c.ChainPEM = ""
	return c
}
func leaf(c certRecord) (*x509.Certificate, error) {
	p, e := tls.X509KeyPair([]byte(c.ChainPEM), []byte(c.KeyPEM))
	if e != nil {
		return nil, e
	}
	return x509.ParseCertificate(p.Certificate[0])
}
func probeHost(host string) string {
	if strings.HasPrefix(host, "*.") {
		return "ngp-check." + host[2:]
	}
	return host
}
func usableCert(c certRecord, hosts []string) error {
	l, e := leaf(c)
	if e != nil {
		return errors.New("证书与私钥无效或不匹配")
	}
	now := time.Now()
	if now.Before(l.NotBefore) || now.After(l.NotAfter) {
		return errors.New("证书不在有效期内")
	}
	for _, h := range hosts {
		if e = l.VerifyHostname(probeHost(h)); e != nil {
			return fmt.Errorf("证书不覆盖 %s", h)
		}
	}
	return nil
}
func (s *Server) certificateRoutes() {
	s.route("GET /api/certificates", true, func(http.ResponseWriter, *http.Request) (any, error) {
		cs, e := list[certRecord](s.db, "certificate")
		for i := range cs {
			cs[i] = cs[i].view()
			configured, err := load[bool](s.db, "public-probe", cs[i].ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			cs[i].PublicProbe = configured
		}
		return cs, e
	})
	s.route("POST /api/certificates", true, s.createCert)
	s.route("POST /api/certificates/{id}/renew", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		c, e := load[certRecord](s.db, "certificate", r.PathValue("id"))
		if e != nil {
			return nil, e
		}
		if c.Status == "cancelled" {
			return nil, problem(409, "证书申请已取消")
		}
		if c.Challenge == "import" {
			return nil, problem(400, "导入证书需要手动替换")
		}
		e = s.queueIssue(c.ID)
		if e != nil {
			return nil, e
		}
		return map[string]string{"status": "issuing"}, nil
	})
	s.route("PUT /api/certificates/{id}", true, s.replaceCert)
	s.route("GET /api/certificates/{id}/checks", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if _, e := load[certRecord](s.db, "certificate", r.PathValue("id")); e != nil {
			return nil, e
		}
		return list[certCheck](s.db, "check:"+r.PathValue("id"))
	})
	s.route("POST /api/certificates/{id}/check", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.checkCertificate(r.Context(), r.PathValue("id"), r.URL.Query().Get("public") == "1")
	})
	s.route("GET /api/certificates/{id}/monitor", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		key := r.PathValue("id")
		if _, e := load[certRecord](s.db, "certificate", key); e != nil {
			return nil, e
		}
		on, e := load[bool](s.db, "public-probe", key)
		if errors.Is(e, sql.ErrNoRows) {
			e = nil
		}
		return map[string]bool{"publicProbe": on}, e
	})
	s.route("PUT /api/certificates/{id}/monitor", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var m struct {
			PublicProbe bool `json:"publicProbe"`
		}
		if e := read(r, &m); e != nil {
			return nil, e
		}
		key := r.PathValue("id")
		if _, e := load[certRecord](s.db, "certificate", key); e != nil {
			return nil, e
		}
		return m, put(s.db, "public-probe", key, m.PublicProbe)
	})
	s.dnsRoutes()
}
func (s *Server) createCert(_ http.ResponseWriter, r *http.Request) (any, error) {
	var c certRecord
	if err := read(r, &c); err != nil {
		return nil, err
	}
	c.ID = id()
	c.Status = "queued"
	c.UpdatedAt = time.Now().UTC()
	c.LastAttempt = time.Time{}
	c.LastError = ""
	c.ExpiresAt = time.Time{}
	c.SiteID, c.AutoPublish, c.AutoPublishError = "", "", ""
	if len(c.Name) > 128 || len(c.Domains) > 100 {
		return nil, problem(400, "证书名称或域名数量超限")
	}
	for i, d := range c.Domains {
		c.Domains[i] = strings.ToLower(strings.TrimSpace(d))
		if !domainOK(c.Domains[i], true) {
			return nil, problem(400, "域名无效")
		}
	}
	if c.ChainPEM != "" || c.KeyPEM != "" {
		c.Challenge = "import"
		l, e := leaf(c)
		if e != nil {
			return nil, problem(400, "证书与私钥无效或不匹配")
		}
		if len(c.Domains) == 0 {
			c.Domains = l.DNSNames
		}
		if e = usableCert(c, c.Domains); e != nil {
			return nil, problem(400, "%s", e)
		}
		c.ExpiresAt = l.NotAfter
		c.Status = "issued"
		c.Credentials = nil
		c.DomainID = ""
	} else if err := validateACMERequest(s.db, &c); err != nil {
		return nil, err
	}
	if len(c.Domains) == 0 {
		return nil, problem(400, "缺少证书域名")
	}
	if c.Name == "" {
		c.Name = c.Domains[0]
	}
	if err := put(s.db, "certificate", c.ID, c); err != nil {
		return nil, err
	}
	if c.Challenge != "import" {
		if err := s.queueIssue(c.ID); err != nil {
			return nil, err
		}
		c.Status = "issuing"
	}
	return c.view(), nil
}

func validateACMERequest(db queryer, c *certRecord) error {
	if c.Challenge != "http-01" && c.Challenge != "dns-01" {
		return problem(400, "请选择 HTTP-01 或 DNS-01")
	}
	email, err := mail.ParseAddress(c.Email)
	if err != nil || email.Name != "" {
		return problem(400, "ACME 账户邮箱无效")
	}
	c.Email = email.Address
	if c.Challenge == "dns-01" {
		if c.DomainID != "" {
			d, err := load[domainAccount](db, "domain", c.DomainID)
			if err != nil {
				return err
			}
			c.DNSProvider, c.Credentials = d.Provider, nil
		} else if !credentialsOK(c.DNSProvider, c.Credentials) {
			return problem(400, "DNS 服务商凭据不完整")
		}
		return nil
	}
	for _, d := range c.Domains {
		if strings.HasPrefix(d, "*.") {
			return problem(400, "泛域名需要 DNS-01")
		}
	}
	c.Credentials, c.DomainID, c.DNSProvider = nil, "", ""
	return nil
}
func (s *Server) replaceCert(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ChainPEM string `json:"chainPem"`
		KeyPEM   string `json:"keyPem"`
	}
	if e := read(r, &in); e != nil {
		return nil, e
	}
	c, e := load[certRecord](s.db, "certificate", r.PathValue("id"))
	if e != nil {
		return nil, e
	}
	if c.Challenge != "import" {
		return nil, problem(409, "此操作仅用于替换导入证书")
	}
	c.ChainPEM, c.KeyPEM = in.ChainPEM, in.KeyPEM
	if e = usableCert(c, c.Domains); e != nil {
		return nil, problem(400, "%s", e)
	}
	if e = s.installCertificate(&c); e != nil {
		return nil, e
	}
	return c.view(), nil
}
func (s *Server) installCertificate(c *certRecord) error {
	l, e := leaf(*c)
	if e != nil {
		return e
	}
	c.ExpiresAt, c.UpdatedAt, c.LastError, c.Status = l.NotAfter, time.Now().UTC(), "", "issued"
	var changed []string
	e = transaction(s.db, func(tx *sql.Tx) error {
		if err := put(tx, "certificate", c.ID, *c); err != nil {
			return err
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.DesiredRevision == 0 {
				continue
			}
			snap, err := revision(tx, n.ID, n.DesiredRevision)
			if err != nil {
				return err
			}
			found := false
			for i, old := range snap.Certificates {
				if old.ID == c.ID {
					for _, site := range snap.Sites {
						if site.CertificateID == c.ID {
							if e := usableCert(*c, site.Domains); e != nil {
								return e
							}
						}
					}
					snap.Certificates[i] = protocol.Certificate{ID: c.ID, ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM}
					found = true
					break
				}
			}
			if found {
				if err = saveRevision(tx, &n, snap); err != nil {
					return err
				}
				changed = append(changed, n.ID)
			}
		}
		return nil
	})
	if e == nil {
		s.wake(changed...)
		s.publishIssuedSite(c)
	}
	return e
}
func (s *Server) queueIssue(id string) error {
	s.issueMu.Lock()
	defer s.issueMu.Unlock()
	if s.issuing[id] {
		return problem(409, "已有签发任务正在执行")
	}
	c, e := load[certRecord](s.db, "certificate", id)
	if e != nil {
		return e
	}
	if c.Status == "cancelled" {
		return problem(409, "证书申请已取消")
	}
	c.Status, c.LastAttempt, c.LastError = "issuing", time.Now().UTC(), ""
	if e = put(s.db, "certificate", id, c); e != nil {
		return e
	}
	s.issuing[id] = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { s.issueMu.Lock(); delete(s.issuing, id); s.issueMu.Unlock() }()
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Minute)
		defer cancel()
		req := certificates.Request{Domains: c.Domains, Email: c.Email, Challenge: c.Challenge, DNSProvider: c.DNSProvider, Credentials: c.Credentials, Staging: c.Staging, PreviousChainPEM: c.ChainPEM}
		var err error
		if c.DomainID != "" {
			var domain domainAccount
			domain, err = load[domainAccount](s.db, "domain", c.DomainID)
			if err == nil {
				req.DNSProvider = domain.Provider
				req.Credentials = domain.Credentials
			}
		}
		if err == nil {
			var chain, key string
			chain, key, err = certificates.Issue(ctx, filepath.Join(s.opts.DataDir, "acme"), req, &challengeEndpoint{s, ctx})
			if err == nil {
				updated := c
				updated.ChainPEM, updated.KeyPEM = chain, key
				err = s.installCertificate(&updated)
			}
		}
		if err != nil {
			c.Status = "failed"
			c.UpdatedAt = time.Now().UTC()
			c.LastError = scrubSecrets(err.Error(), req.Credentials)
			_ = put(s.db, "certificate", c.ID, c)
			s.notice("cert:issue:"+c.ID, "renew_failed", "证书签发或续期失败", c.Name+" "+c.LastError)
		}
	}()
	return nil
}
func scrubSecrets(msg string, creds map[string]string) string {
	for _, v := range creds {
		if len(v) > 3 {
			msg = strings.ReplaceAll(msg, v, "***")
		}
	}
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	return msg
}

type challengeEndpoint struct {
	s   *Server
	ctx context.Context
}

func (p *challengeEndpoint) Present(domain, token, auth string) error {
	revs, err := p.rewrite(domain, token, auth, true)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
	defer cancel()
	err = waitUntil(ctx, 400*time.Millisecond, func() (bool, error) {
		for node := range revs {
			n, e := load[Node](p.s.db, "node", node)
			if e != nil {
				return false, e
			}
			if n.ApplyError != "" && n.DesiredRevision == n.AttemptedRevision {
				return false, fmt.Errorf("节点 %s 验证配置失败: %s", n.Name, n.ApplyError)
			}
			if n.AppliedRevision == 0 {
				return false, nil
			}
			snap, e := revision(p.s.db, node, n.AppliedRevision)
			if e != nil {
				return false, e
			}
			has := slices.ContainsFunc(snap.Challenges, func(c protocol.Challenge) bool { return c.Domain == domain && c.Token == token })
			if !has {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		_ = p.CleanUp(domain, token, auth)
	}
	return err
}
func (p *challengeEndpoint) CleanUp(domain, token, auth string) error {
	_, e := p.rewrite(domain, token, auth, false)
	return e
}
func (p *challengeEndpoint) rewrite(domain, token, auth string, add bool) (map[string]int64, error) {
	revs := map[string]int64{}
	err := transaction(p.s.db, func(tx *sql.Tx) error {
		nodes, e := list[Node](tx, "node")
		if e != nil {
			return e
		}
		sites, e := list[protocol.Site](tx, "site")
		if e != nil {
			return e
		}
		for _, n := range nodes {
			snap := protocol.Snapshot{}
			if n.DesiredRevision > 0 {
				snap, e = revision(tx, n.ID, n.DesiredRevision)
				if e != nil {
					return e
				}
			} else {
				snap.LogPolicy, e = logPolicy(tx)
				if e != nil {
					return e
				}
			}
			if add {
				match := false
				for _, site := range snap.Sites {
					if slices.Contains(site.Domains, domain) {
						match = true
						break
					}
				}
				if !match {
					for _, site := range sites {
						if site.Enabled && slices.Contains(site.NodeIDs, n.ID) && slices.Contains(site.Domains, domain) {
							match = true
							break
						}
					}
				}
				if !match {
					continue
				}
				snap.Challenges = append(snap.Challenges, protocol.Challenge{Domain: domain, Token: token, KeyAuthorization: auth})
			} else {
				prev := len(snap.Challenges)
				snap.Challenges = slices.DeleteFunc(snap.Challenges, func(c protocol.Challenge) bool { return c.Domain == domain && c.Token == token })
				if len(snap.Challenges) == prev {
					continue
				}
			}
			if _, e = validateRendered(snap); e != nil {
				return e
			}
			if e = saveRevision(tx, &n, snap); e != nil {
				return e
			}
			revs[n.ID] = n.DesiredRevision
		}
		if add && len(revs) == 0 {
			return errors.New("HTTP-01 需要先建立绑定该域名和 Worker 的服务")
		}
		return nil
	})
	if err == nil {
		for n := range revs {
			p.s.wake(n)
		}
	}
	return revs, err
}

type certCheck struct {
	Scope         string    `json:"scope"`
	ID            string    `json:"id"`
	CertificateID string    `json:"certificateId"`
	NodeID        string    `json:"nodeId"`
	Domain        string    `json:"domain"`
	Address       string    `json:"address"`
	Port          int       `json:"port"`
	Time          time.Time `json:"time"`
	OK            bool      `json:"ok"`
	Error         string    `json:"error,omitempty"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Fingerprint   string    `json:"fingerprint,omitempty"`
}

func tlsConfig(c certRecord, host string) *tls.Config {
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		// A staging or private CA is valid here. Pin the configured leaf DER, then verify name and lifetime.
		expected, err := leaf(c)
		if err != nil {
			return err
		}
		if len(cs.PeerCertificates) == 0 || !cs.PeerCertificates[0].Equal(expected) {
			return errors.New("节点证书指纹与已配置证书不匹配")
		}
		return usableCert(c, []string{host})
	}}
}
func (s *Server) checkCertificate(ctx context.Context, certID string, forcePublic bool) ([]certCheck, error) {
	c, e := load[certRecord](s.db, "certificate", certID)
	if e != nil {
		return nil, e
	}
	nodes, e := list[Node](s.db, "node")
	if e != nil {
		return nil, e
	}
	out := []certCheck{}
	for _, n := range nodes {
		if n.DesiredRevision == 0 {
			continue
		}
		snap, e := revision(s.db, n.ID, n.DesiredRevision)
		if e != nil {
			return nil, e
		}
		for _, site := range snap.Sites {
			if site.CertificateID != certID || site.HTTPSPort == 0 {
				continue
			}
			for _, d := range site.Domains {
				host := probeHost(d)
				check := certCheck{Scope: "node", ID: n.ID + "/" + d + "/" + strconv.Itoa(site.HTTPSPort), CertificateID: certID, NodeID: n.ID, Domain: d, Address: n.Address, Port: site.HTTPSPort, Time: time.Now().UTC()}
				probeTLS(ctx, &check, tlsConfig(c, host))
				if !check.OK {
					s.notice("tls:"+certID+":"+check.ID, "tls_failed", "节点 TLS 检查失败", n.Name+" "+d+" "+check.Error)
				}
				if e = put(s.db, "check:"+certID, check.ID, check); e != nil {
					return nil, e
				}
				out = append(out, check)
			}
		}
	}
	public, err := load[bool](s.db, "public-probe", certID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if public || forcePublic {
		for _, d := range c.Domains {
			// Wildcards require a concrete deployed hostname; guessing one can trigger misleading alarms.
			if strings.HasPrefix(d, "*.") {
				continue
			}
			check := certCheck{Scope: "public", ID: "public/" + d, CertificateID: certID, Domain: d, Address: d, Port: 443, Time: time.Now().UTC()}
			probeTLS(ctx, &check, &tls.Config{ServerName: d, MinVersion: tls.VersionTLS12})
			if !check.OK {
				s.notice("public-tls:"+certID+":"+d, "tls_failed", "公网入口 TLS 检查失败", d+" "+check.Error)
			}
			if e = put(s.db, "check:"+certID, check.ID, check); e != nil {
				return nil, e
			}
			out = append(out, check)
		}
	}
	return out, nil
}
func probeTLS(ctx context.Context, c *certCheck, conf *tls.Config) {
	if c.Address == "" {
		c.Error = "缺少可探测地址"
		return
	}
	dial := tls.Dialer{Config: conf, NetDialer: &net.Dialer{Timeout: 4 * time.Second}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(c.Address, strconv.Itoa(c.Port)))
	if err != nil {
		c.Error = err.Error()
		return
	}
	defer conn.Close()
	pc := conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	fp := sha256.Sum256(pc.Raw)
	c.Fingerprint = hex.EncodeToString(fp[:])
	c.ExpiresAt = pc.NotAfter
	c.OK = true
}
func (s *Server) startBackground() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
				s.maintainNodes()
			}
		}
	}()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		first := true
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
				s.maintenance(first)
				first = false
				timer.Reset(time.Hour)
			}
		}
	}()
}
func (s *Server) maintenance(first bool) {
	s.checkSSLMonitors(s.ctx)
	cs, e := list[certRecord](s.db, "certificate")
	if e != nil {
		return
	}
	for _, c := range cs {
		if s.ctx.Err() != nil {
			return
		}
		if c.Status == "cancelled" {
			continue
		}
		if c.Status == "issued" && c.AutoPublish == "pending" {
			s.publishIssuedSite(&c)
		}
		if !c.ExpiresAt.IsZero() && time.Until(c.ExpiresAt) <= 30*24*time.Hour {
			kind, title := "cert_expiring", "证书即将到期"
			if time.Until(c.ExpiresAt) <= 0 {
				kind, title = "cert_expired", "证书已过期"
			}
			s.notice("expiry:"+c.ID+":"+kind, kind, title, c.Name+" "+c.ExpiresAt.Format(time.RFC3339))
		}
		due := c.ExpiresAt.IsZero() || time.Until(c.ExpiresAt) <= 30*24*time.Hour
		if c.Challenge != "import" && due && (time.Since(c.LastAttempt) >= 12*time.Hour || first && (c.Status == "issuing" || c.Status == "queued")) {
			_ = s.queueIssue(c.ID)
		}
		if c.ChainPEM != "" {
			_, _ = s.checkCertificate(s.ctx, c.ID, false)
		}
	}
}
