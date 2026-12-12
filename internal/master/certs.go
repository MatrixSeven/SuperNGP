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
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/certificates"
	"super-ngp/internal/protocol"
)

type certRecord struct {
	IssuerWorkerID   string            `json:"issuerWorkerId,omitempty"`
	HTTP01NodeIDs    []string          `json:"http01NodeIds,omitempty"`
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
	IssuedAt         *time.Time        `json:"issuedAt,omitempty"`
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
	c.IssuedAt = nil
	if c.ChainPEM != "" {
		if issued, err := parseCertificateChain(c.ChainPEM); err == nil {
			start := issued.NotBefore.UTC()
			c.IssuedAt = &start
		}
	}
	c.HasCredentials = len(c.Credentials) > 0 || c.DomainID != ""
	c.Credentials = nil
	c.KeyPEM = ""
	c.ChainPEM = ""
	return c
}
func leaf(c certRecord) (*x509.Certificate, error) {
	p, e := tls.X509KeyPair([]byte(c.ChainPEM), []byte(c.KeyPEM))
	if e != nil || p.Leaf != nil {
		return p.Leaf, e
	}
	// Go 1.26 can disable Leaf population with GODEBUG=x509keypairleaf=0.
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
	return usableLeaf(l, hosts)
}

func usableLeaf(l *x509.Certificate, hosts []string) error {
	now := time.Now()
	if now.Before(l.NotBefore) || !now.Before(l.NotAfter) {
		return errors.New("证书不在有效期内")
	}
	for _, h := range hosts {
		if strings.HasPrefix(h, "*.") {
			if slices.ContainsFunc(l.DNSNames, func(name string) bool { return strings.EqualFold(name, h) }) {
				continue
			}
		} else if l.VerifyHostname(h) == nil {
			continue
		}
		return fmt.Errorf("证书不覆盖 %s", h)
	}
	return nil
}
func (s *Server) certificateRoutes() {
	s.route("POST /api/certificates/http01-ingress", true, s.previewHTTPIngress)
	s.route("GET /api/certificates/{id}/deployments", true, s.certificateDeployments)
	s.route("POST /api/certificates/{id}/sync", true, s.syncIssuedCertificate)
	s.conditionalRoute("GET /api/certificates", func(http.ResponseWriter, *http.Request) (any, error) {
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
	s.route("DELETE /api/certificates/{id}", true, s.deleteCertificate)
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
		if c.Challenge == "http-01" {
			var in struct {
				Nodes *[]string `json:"http01NodeIds"`
			}
			if r.ContentLength != 0 {
				if err := read(r, &in); err != nil {
					return nil, err
				}
			}
			s.expireHTTPJobs()
			err := transaction(s.db, func(tx *sql.Tx) error {
				fresh, err := load[certRecord](tx, "certificate", c.ID)
				if err != nil {
					return err
				}
				if fresh.Status == "cancelled" {
					return problem(409, "证书申请已取消")
				}
				if in.Nodes != nil {
					fresh.HTTP01NodeIDs = *in.Nodes
				}
				err = beginHTTPJob(tx, &fresh)
				c = fresh
				return err
			})
			if err == nil {
				s.wake(c.IssuerWorkerID)
			}
			return c.view(), err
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
		return m, transaction(s.db, func(tx *sql.Tx) error {
			if _, e := load[certRecord](tx, "certificate", key); e != nil {
				return e
			}
			return put(tx, "public-probe", key, m.PublicProbe)
		})
	})
	s.dnsRoutes()
	s.workerCertificateRoutes()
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
	c.IssuedAt = nil
	c.ExpiresAt = time.Time{}
	c.SiteID, c.AutoPublish, c.AutoPublishError, c.IssuerWorkerID = "", "", "", ""
	if len(c.Name) > 128 || len(c.Domains) > 100 {
		return nil, problem(400, "证书名称或域名数量超限")
	}
	for i, d := range c.Domains {
		c.Domains[i] = protocol.CanonicalHost(d)
		if !protocol.HostIP(c.Domains[i]).IsValid() && !domainOK(c.Domains[i], true) {
			return nil, problem(400, "域名或 IP 地址无效")
		}
	}
	c.Domains = uniqueCertificateNames(c.Domains)
	if c.ChainPEM != "" || c.KeyPEM != "" {
		c.Challenge = "import"
		l, e := leaf(c)
		if e != nil {
			return nil, problem(400, "证书与私钥无效或不匹配")
		}
		if len(c.Domains) == 0 {
			c.Domains = slices.Clone(l.DNSNames)
			for _, ip := range l.IPAddresses {
				c.Domains = append(c.Domains, ip.String())
			}
		}
		if e = usableLeaf(l, c.Domains); e != nil {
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
	if c.Challenge == "http-01" {
		err := transaction(s.db, func(tx *sql.Tx) error { return beginHTTPJob(tx, &c) })
		if err == nil {
			s.wake(c.IssuerWorkerID)
		}
		return c.view(), err
	}
	c.HTTP01NodeIDs = nil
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

func uniqueCertificateNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	return slices.DeleteFunc(names, func(name string) bool {
		duplicate := seen[name]
		seen[name] = true
		return duplicate
	})
}

var sharedIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func validateACMERequest(db queryer, c *certRecord) error {
	if c.Challenge != "http-01" && c.Challenge != "dns-01" {
		return problem(400, "请选择 HTTP-01 或 DNS-01")
	}
	c.Email = strings.TrimSpace(c.Email)
	hasIP := protocol.HasIPHost(c.Domains)
	if hasIP {
		if c.Challenge != "http-01" {
			return problem(400, "公网 IP 证书需要 HTTP-01 验证")
		}
		if c.Email == "" {
			return problem(400, "申请 IP 证书需要填写联系邮箱")
		}
		for _, name := range c.Domains {
			if ip := protocol.HostIP(name); ip.IsValid() && (!ip.IsGlobalUnicast() || ip.IsPrivate() || sharedIPv4.Contains(ip)) {
				return problem(400, "%s 不是可公开验证的 IP 地址", name)
			}
		}
	}
	if c.Email == "" && len(c.Domains) != 0 {
		c.Email = "admin@" + strings.TrimPrefix(c.Domains[0], "*.")
	}
	email, err := mail.ParseAddress(c.Email)
	if err != nil || email.Name != "" {
		return problem(400, "ACME 账户邮箱无效")
	}
	c.Email = email.Address
	if c.Challenge == "dns-01" {
		c.HTTP01NodeIDs = nil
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
	var changed []string
	e := transaction(s.db, func(tx *sql.Tx) error { var err error; changed, err = installInTransaction(tx, c); return err })
	if e == nil {
		s.wake(changed...)
		s.publishIssuedSite(c)
	}
	return e
}
func installInTransaction(tx *sql.Tx, c *certRecord) ([]string, error) {
	if err := tx.QueryRow("SELECT 1 FROM objects WHERE kind='certificate' AND id=?", c.ID).Scan(new(int)); err != nil {
		return nil, err
	}
	l, e := leaf(*c)
	if e != nil {
		return nil, e
	}
	c.ExpiresAt, c.UpdatedAt, c.LastError, c.Status = l.NotAfter, time.Now().UTC(), "", "issued"
	var changed []string
	if err := put(tx, "certificate", c.ID, *c); err != nil {
		return nil, err
	}
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n.DesiredRevision == 0 || n.RetiredAt != nil || n.DetachPending {
			continue
		}
		// Keep restored identities frozen. If a certificate changes after
		// approval but before the receipt, request a fresh recovery decision.
		if n.recovering() && n.Recovery.State != "reconciling" {
			continue
		}
		snap, err := revision(tx, n.ID, n.DesiredRevision)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(snap.Certificates, func(old protocol.Certificate) bool { return old.ID == c.ID })
		if i < 0 {
			continue
		}
		if n.recovering() {
			if old := snap.Certificates[i]; old.ChainPEM != c.ChainPEM || old.KeyPEM != c.KeyPEM {
				n.Recovery.State, n.Recovery.Error = "observed", "恢复期间证书已更新，请等待最新回报并重新确认恢复"
				n.Recovery.ObservedAt = nil
				if err := put(tx, "node", n.ID, n); err != nil {
					return nil, err
				}
			}
			continue
		}
		for _, site := range snap.Sites {
			if site.CertificateID == c.ID {
				if err := usableLeaf(l, site.Domains); err != nil {
					return nil, err
				}
			}
		}
		snap.Certificates[i] = protocol.Certificate{ID: c.ID, ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM}
		if err = saveRevision(tx, &n, snap); err != nil {
			return nil, err
		}
		changed = append(changed, n.ID)
	}
	return changed, nil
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
	if c.Challenge == "http-01" {
		e := transaction(s.db, func(tx *sql.Tx) error {
			current, e := load[certRecord](tx, "certificate", id)
			if e != nil {
				return e
			}
			c = current
			return beginHTTPJob(tx, &c)
		})
		if e == nil {
			s.wake(c.IssuerWorkerID)
		}
		return e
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
			req.DNSJournal = s.dnsJournal(c, req.DNSProvider)
			var chain, key string
			chain, key, err = certificates.Issue(ctx, filepath.Join(s.opts.DataDir, "acme"), req, nil)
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

type certCheck struct {
	Scope         string     `json:"scope"`
	ID            string     `json:"id"`
	CertificateID string     `json:"certificateId"`
	NodeID        string     `json:"nodeId"`
	Domain        string     `json:"domain"`
	Address       string     `json:"address"`
	Port          int        `json:"port"`
	Time          time.Time  `json:"time"`
	OK            bool       `json:"ok"`
	Error         string     `json:"error,omitempty"`
	IssuedAt      *time.Time `json:"issuedAt,omitempty"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	Fingerprint   string     `json:"fingerprint,omitempty"`
	Issuer        string     `json:"issuer,omitempty"`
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
		return usableLeaf(expected, []string{host})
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
		if n.DesiredRevision == 0 || n.RetiredAt != nil || n.DetachPending || n.recovering() {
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
				if e = s.saveCertificateCheck(check); e != nil {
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
			if e = s.saveCertificateCheck(check); e != nil {
				return nil, e
			}
			out = append(out, check)
		}
	}
	return out, nil
}
func (s *Server) saveCertificateCheck(check certCheck) error {
	return transaction(s.db, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRow("SELECT 1 FROM objects WHERE kind='certificate' AND id=?", check.CertificateID).Scan(&exists)
		if err != nil {
			return err
		}
		return put(tx, "check:"+check.CertificateID, check.ID, check)
	})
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
	start := pc.NotBefore.UTC()
	c.IssuedAt = &start
	c.ExpiresAt = pc.NotAfter
	c.Issuer = pc.Issuer.CommonName
	if len(pc.Issuer.Organization) > 0 {
		c.Issuer = pc.Issuer.Organization[0]
		if pc.Issuer.CommonName != "" && pc.Issuer.CommonName != c.Issuer {
			c.Issuer += " · " + pc.Issuer.CommonName
		}
	}
	c.OK = true
}
func (s *Server) startBackground() {
	s.startDNSCleanup()
	s.maintenanceStarted = time.Now()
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
				s.expireHTTPJobs()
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
	s.expireHTTPJobs()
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
		renewBefore, retryAfter := certificateRenewalWindow(c)
		remaining := time.Until(c.ExpiresAt)
		if !c.ExpiresAt.IsZero() && remaining <= renewBefore {
			kind, title := "cert_expiring", "证书即将到期"
			if remaining <= 0 {
				kind, title = "cert_expired", "证书已过期"
			}
			s.notice("expiry:"+c.ID+":"+kind, kind, title, c.Name+" "+c.ExpiresAt.Format(time.RFC3339))
		}
		due := c.ExpiresAt.IsZero() || remaining <= renewBefore
		if c.Challenge != "import" && due && (time.Since(c.LastAttempt) >= retryAfter || first && (c.Status == "issuing" || c.Status == "queued")) {
			if err := s.queueIssue(c.ID); err != nil && c.Challenge == "http-01" {
				s.recordUnassignedHTTPFailure(c.ID, err)
			}
		}
		if c.ChainPEM != "" {
			_, _ = s.checkCertificate(s.ctx, c.ID, false)
		}
	}
}

func certificateRenewalWindow(c certRecord) (before, retry time.Duration) {
	if protocol.HasIPHost(c.Domains) {
		// Let's Encrypt IP certificates are valid for 160 hours.
		return 48 * time.Hour, 2 * time.Hour
	}
	return 30 * 24 * time.Hour, 12 * time.Hour
}
