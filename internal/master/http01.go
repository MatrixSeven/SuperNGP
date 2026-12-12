package master

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type http01Job struct {
	protocol.CertificateJob
	Ingress map[string][]string `json:"ingress"`
}

var activeHTTPJob = problem(409, "此证书已有 Worker 签发任务")
var acmeToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

func beginHTTPJob(tx *sql.Tx, c *certRecord) error {
	var exists int
	if err := tx.QueryRow("SELECT 1 FROM http01_jobs WHERE certificate=? AND status='active'", c.ID).Scan(&exists); err == nil {
		return activeHTTPJob
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return err
	}
	ingress, err := challengeIngress(tx, *c, nodes)
	if err != nil {
		return err
	}
	eligible := map[string]bool{}
	for _, ids := range ingress {
		for _, id := range ids {
			eligible[id] = true
		}
	}
	signer := ""
	best := -1
	hasIP := protocol.HasIPHost(c.Domains)
	for _, n := range nodes {
		if !eligible[n.ID] || !slices.Contains(n.Capabilities, protocol.HTTP01Capability) ||
			hasIP && !slices.Contains(n.Capabilities, protocol.IPCertificateCapability) {
			continue
		}
		priority := 0
		if nodeStatus(n).Status == "online" {
			priority += 2
		}
		if n.ID == c.IssuerWorkerID {
			priority++
		}
		if priority > best {
			signer, best = n.ID, priority
		}
	}
	if signer == "" {
		if hasIP {
			return problem(409, "请先升级入口机器以支持公网 IP 签发，并等待心跳")
		}
		return problem(409, "入口 Worker 尚未报告 acme-http01 能力，请先升级并等待首次心跳")
	}
	now := time.Now().UTC()
	job := http01Job{CertificateJob: protocol.CertificateJob{ID: id(), CertificateID: c.ID, Domains: c.Domains, Email: c.Email, Staging: c.Staging, Deadline: now.Truncate(time.Second).Add(20 * time.Minute)}, Ingress: ingress}
	if c.IssuerWorkerID == signer {
		job.PreviousChainPEM = c.ChainPEM
	}
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO http01_jobs(id,certificate,worker,deadline,status,body) VALUES(?,?,?,?,'active',?)", job.ID, c.ID, signer, job.Deadline.Unix(), body); err != nil {
		return err
	}
	c.Status, c.IssuerWorkerID, c.LastError, c.LastAttempt, c.UpdatedAt = "issuing", signer, "", now, now
	return put(tx, "certificate", c.ID, *c)
}

func matchesIngressDomain(pattern, domain string) bool {
	return pattern == domain || strings.HasPrefix(pattern, "*.") && strings.HasSuffix(domain, pattern[1:])
}

func challengeIngress(db queryer, c certRecord, nodes []Node) (map[string][]string, error) {
	registered := map[string]bool{}
	exited := map[string]bool{}
	for _, n := range nodes {
		exited[n.ID] = n.RetiredAt != nil || n.Detached || n.recoveryRevoked()
		registered[n.ID] = n.OS != "" && !exited[n.ID] && !n.DetachPending && !n.recovering()
	}
	selected := map[string][]string{}
	add := func(domain, node string) error {
		if len(c.HTTP01NodeIDs) == 0 && exited[node] {
			return nil
		}
		if !registered[node] {
			if len(c.HTTP01NodeIDs) > 0 {
				return problem(409, "指定的 HTTP-01 入口 %s 已退出、未接入或正在恢复，请重新指定或改为自动选择", node)
			}
			return problem(409, "域名 %s 的入口 Worker %s 尚未接入或正在恢复", domain, node)
		}
		if !slices.Contains(selected[domain], node) {
			selected[domain] = append(selected[domain], node)
		}
		return nil
	}
	if len(c.HTTP01NodeIDs) > 0 {
		if len(c.HTTP01NodeIDs) > 1024 {
			return nil, problem(400, "入口 Worker 数量超出上限")
		}
		for _, domain := range c.Domains {
			for _, n := range c.HTTP01NodeIDs {
				if err := add(domain, n); err != nil {
					return nil, err
				}
			}
		}
		return selected, nil
	}
	match := func(site protocol.Site, ids []string) error {
		if !site.Enabled || c.SiteID != "" && site.ID != c.SiteID {
			return nil
		}
		for _, d := range c.Domains {
			for _, pattern := range site.Domains {
				if matchesIngressDomain(pattern, d) {
					for _, n := range ids {
						if err := add(d, n); err != nil {
							return err
						}
					}
					break
				}
			}
		}
		return nil
	}
	sites, e := list[protocol.Site](db, "site")
	if e != nil {
		return nil, e
	}
	for _, site := range sites {
		if e := match(site, site.NodeIDs); e != nil {
			return nil, e
		}
	}
	// The applied and desired revisions can differ during rollout or DNS drain.
	// Both may receive real challenge requests even after a draft assignment moves.
	for _, n := range nodes {
		if exited[n.ID] {
			continue
		}
		revs := []int64{n.DesiredRevision}
		if n.AppliedRevision != n.DesiredRevision {
			revs = append(revs, n.AppliedRevision)
		}
		for _, rev := range revs {
			if rev == 0 {
				continue
			}
			snap, e := revision(db, n.ID, rev)
			if e != nil {
				return nil, e
			}
			for _, site := range snap.Sites {
				if e := match(site, []string{n.ID}); e != nil {
					return nil, e
				}
			}
		}
	}
	for _, d := range c.Domains {
		if len(selected[d]) == 0 {
			return nil, problem(409, "域名 %s 没有可用的 HTTP-01 入口，请先在服务配置中分配 Worker", d)
		}
	}
	return selected, nil
}

// Use the same assignment and rollout rules as signing. This is a local
// candidate list only, never a claim that public DNS points to these nodes.
func (s *Server) previewHTTPIngress(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Domains []string `json:"domains"`
		SiteID  string   `json:"siteId"`
		Nodes   []string `json:"http01NodeIds"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if len(in.Domains) == 0 || len(in.Domains) > 100 {
		return nil, problem(400, "请指定 1–100 个验证域名")
	}
	for i, domain := range in.Domains {
		in.Domains[i] = protocol.CanonicalHost(domain)
		if !protocol.HostIP(in.Domains[i]).IsValid() && !domainOK(in.Domains[i], false) {
			return nil, problem(400, "域名或 IP 地址无效")
		}
	}
	c := certRecord{Domains: uniqueCertificateNames(in.Domains), SiteID: in.SiteID, HTTP01NodeIDs: in.Nodes}
	result := map[string][]string{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		selected, err := challengeIngress(tx, c, nodes)
		if err != nil {
			return err
		}
		names := map[string]string{}
		for _, node := range nodes {
			names[node.ID] = node.Name
		}
		for domain, ids := range selected {
			for _, id := range ids {
				result[domain] = append(result[domain], names[id])
			}
		}
		return nil
	})
	return result, err
}

func nextHTTPJob(db queryer, node string) (*protocol.CertificateJob, error) {
	var body []byte
	e := db.QueryRow("SELECT body FROM http01_jobs WHERE worker=? AND status='active' AND deadline>? ORDER BY rowid LIMIT 1", node, time.Now().Unix()).Scan(&body)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var job http01Job
	if e = json.Unmarshal(body, &job); e != nil {
		return nil, e
	}
	return &job.CertificateJob, nil
}
func readHTTPJob(db queryer, id string) (job http01Job, node, status, result string, err error) {
	var body []byte
	err = db.QueryRow("SELECT worker,status,result,body FROM http01_jobs WHERE id=?", id).Scan(&node, &status, &result, &body)
	if err == nil {
		err = json.Unmarshal(body, &job)
	}
	return
}
func (s *Server) workerCertificateRoutes() {
	s.route("POST "+protocol.CertificatePath+"{id}/challenge", false, s.workerChallenge)
	s.route("POST "+protocol.CertificatePath+"{id}/result", false, s.workerCertificateResult)
}
func assignedHTTPJob(tx *sql.Tx, r *http.Request, nodeID string) (http01Job, string, string, error) {
	owner, e := workerIdentity(tx, r)
	if e != nil {
		return http01Job{}, "", "", e
	}
	n, e := load[Node](tx, "node", owner)
	if e != nil {
		return http01Job{}, "", "", e
	}
	if n.recovering() {
		return http01Job{}, "", "", problem(409, "Worker 正在恢复对账")
	}
	job, node, state, result, e := readHTTPJob(tx, r.PathValue("id"))
	if e != nil {
		return job, "", "", e
	}
	if nodeID != owner || node != owner {
		return job, "", "", problem(403, "此签发任务未分配给当前 Worker")
	}
	return job, state, result, nil
}
func checkActiveJob(job http01Job, status string) error {
	if !time.Now().Before(job.Deadline) || status == "expired" {
		return problem(410, "签发任务已过期")
	}
	if status != "active" {
		return problem(409, "签发任务已结束")
	}
	return nil
}
func (s *Server) workerChallenge(_ http.ResponseWriter, r *http.Request) (any, error) {
	if _, e := workerIdentity(s.db, r); e != nil {
		return nil, e
	}
	var in protocol.CertificateChallenge
	if e := read(r, &in); e != nil {
		return nil, e
	}
	if in.Action != "present" && in.Action != "cleanup" || !acmeToken.MatchString(in.Token) {
		return nil, problem(400, "HTTP-01 操作或验证 token 无效")
	}
	if in.Action == "present" {
		thumb, ok := strings.CutPrefix(in.KeyAuthorization, in.Token+".")
		if !ok || !acmeToken.MatchString(thumb) {
			return nil, problem(400, "HTTP-01 验证内容无效")
		}
	}
	var nodes []string
	var deadline time.Time
	in.Domain = protocol.CanonicalHost(in.Domain)
	ch := protocol.Challenge{Domain: in.Domain, Token: in.Token, KeyAuthorization: in.KeyAuthorization}
	err := transaction(s.db, func(tx *sql.Tx) error {
		job, status, _, e := assignedHTTPJob(tx, r, in.NodeID)
		if e != nil {
			return e
		}
		if e = checkActiveJob(job, status); e != nil {
			return e
		}
		nodes = job.Ingress[in.Domain]
		if len(nodes) == 0 {
			return problem(403, "域名不在签发任务范围内")
		}
		deadline = job.Deadline
		var owner, authorization string
		e = tx.QueryRow("SELECT job,authorization FROM http01_challenges WHERE domain=? AND token=?", ch.Domain, ch.Token).Scan(&owner, &authorization)
		found := e == nil
		if !found && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if found && owner != job.ID {
			return problem(409, "验证 token 已被另一任务占用")
		}
		if in.Action == "cleanup" && !found {
			return nil
		}
		if in.Action == "present" {
			if found && authorization != ch.KeyAuthorization {
				return problem(409, "验证 token 内容不匹配")
			}
			if !found {
				if _, e = tx.Exec("INSERT INTO http01_challenges(domain,token,job,authorization) VALUES(?,?,?,?)", ch.Domain, ch.Token, job.ID, ch.KeyAuthorization); e != nil {
					return e
				}
			}
		} else {
			if _, e = tx.Exec("DELETE FROM http01_challenges WHERE job=? AND domain=? AND token=?", job.ID, ch.Domain, ch.Token); e != nil {
				return e
			}
		}
		return writeChallenge(tx, nodes, ch, in.Action == "present")
	})
	if err != nil {
		return nil, err
	}
	s.wake(nodes...)
	if in.Action == "cleanup" {
		return ok(), nil
	}
	ctx, cancel := context.WithDeadline(r.Context(), minTime(deadline, time.Now().Add(2*time.Minute)))
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	err = waitUntil(ctx, 250*time.Millisecond, func() (bool, error) {
		for _, id := range nodes {
			n, e := load[Node](s.db, "node", id)
			if e != nil {
				return false, e
			}
			if n.ApplyError != "" && n.DesiredRevision == n.AttemptedRevision {
				return false, problem(409, "入口 Worker %s 发布验证配置失败：%s", n.Name, n.ApplyError)
			}
			if n.AppliedRevision == 0 {
				return false, nil
			}
			snap, e := revision(s.db, id, n.AppliedRevision)
			if e != nil {
				return false, e
			}
			if !slices.ContainsFunc(snap.Challenges, func(v protocol.Challenge) bool {
				return v.Domain == ch.Domain && v.Token == ch.Token && v.KeyAuthorization == ch.KeyAuthorization
			}) {
				return false, nil
			}
		}
		return true, nil
	})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, problem(504, "等待入口 Worker 确认 HTTP-01 配置超时")
	}
	return ok(), err
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func writeChallenge(tx *sql.Tx, nodes []string, ch protocol.Challenge, add bool) error {
	// An initial certificate can precede the site's first runnable snapshot.
	// Copy only its ingress address-family selection into the challenge.
	var drafts []protocol.Site
	if add {
		var err error
		drafts, err = list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
	}
	for _, id := range nodes {
		n, e := load[Node](tx, "node", id)
		if e != nil {
			return e
		}
		var snap protocol.Snapshot
		if n.DesiredRevision > 0 {
			snap, e = revision(tx, id, n.DesiredRevision)
		} else {
			snap.LogPolicy, e = logPolicy(tx)
		}
		if e != nil {
			return e
		}
		i := slices.IndexFunc(snap.Challenges, func(v protocol.Challenge) bool { return v.Domain == ch.Domain && v.Token == ch.Token })
		if add {
			if i >= 0 {
				if snap.Challenges[i].KeyAuthorization != ch.KeyAuthorization {
					return problem(409, "节点存在同名但内容不同的验证 token")
				}
				continue
			}
			entry := ch
			dualSite := func(site protocol.Site) bool {
				return site.Enabled && site.ListensIPv6() && slices.ContainsFunc(site.Domains, func(d string) bool { return matchesIngressDomain(d, ch.Domain) })
			}
			entry.IPv6 = protocol.HostIP(ch.Domain).Is6() || slices.ContainsFunc(snap.Sites, dualSite) || slices.ContainsFunc(drafts, func(site protocol.Site) bool { return slices.Contains(site.NodeIDs, id) && dualSite(site) })
			snap.Challenges = append(snap.Challenges, entry)
			if err := checkCapabilities(n, snap); err != nil {
				return err
			}
		} else {
			if i < 0 {
				continue
			}
			snap.Challenges = slices.Delete(snap.Challenges, i, i+1)
		}
		if _, e = validateRendered(snap); e != nil {
			return e
		}
		if e = saveRevision(tx, &n, snap); e != nil {
			return e
		}
	}
	return nil
}

func clearJobChallenges(tx *sql.Tx, job http01Job) ([]string, error) {
	rows, e := tx.Query("SELECT domain,token FROM http01_challenges WHERE job=?", job.ID)
	if e != nil {
		return nil, e
	}
	var tokens []protocol.Challenge
	for rows.Next() {
		var ch protocol.Challenge
		if e = rows.Scan(&ch.Domain, &ch.Token); e != nil {
			rows.Close()
			return nil, e
		}
		tokens = append(tokens, ch)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	var changed []string
	for _, ch := range tokens {
		targets := job.Ingress[ch.Domain]
		if e = writeChallenge(tx, targets, ch, false); e != nil {
			return nil, e
		}
		changed = append(changed, targets...)
	}
	_, e = tx.Exec("DELETE FROM http01_challenges WHERE job=?", job.ID)
	return changed, e
}

func validateIssuedMaterial(job http01Job, in protocol.CertificateResult) error {
	pair, err := tls.X509KeyPair([]byte(in.ChainPEM), []byte(in.KeyPEM))
	if err != nil {
		return problem(400, "证书链与私钥不匹配或格式错误")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA {
		return problem(400, "签发结果不是服务器终端证书")
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return problem(400, "签发证书当前无效")
	}
	names := map[string]bool{}
	for _, d := range job.Domains {
		if ip := protocol.HostIP(d); ip.IsValid() {
			names["ip:"+ip.String()] = true
		} else {
			names["dns:"+strings.ToLower(d)] = true
		}
	}
	if len(leaf.DNSNames)+len(leaf.IPAddresses) != len(names) || len(leaf.EmailAddresses)+len(leaf.URIs) != 0 {
		return problem(400, "SAN 与申请的域名或 IP 集合不一致")
	}
	for _, d := range leaf.DNSNames {
		d = "dns:" + strings.ToLower(d)
		if !names[d] {
			return problem(400, "SAN 含未申请的域名")
		}
		delete(names, d)
	}
	for _, ip := range leaf.IPAddresses {
		name := "ip:" + ip.String()
		if !names[name] {
			return problem(400, "SAN 含未申请的 IP 地址")
		}
		delete(names, name)
	}
	if len(leaf.ExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny) {
		return problem(400, "证书用途不包含 TLS 服务端")
	}
	if !job.Staging {
		pool := x509.NewCertPool()
		for _, der := range pair.Certificate[1:] {
			c, e := x509.ParseCertificate(der)
			if e != nil {
				return problem(400, "签发链中含无效证书")
			}
			pool.AddCert(c)
		}
		if _, err = leaf.Verify(x509.VerifyOptions{DNSName: job.Domains[0], Intermediates: pool}); err != nil {
			return problem(400, "生产签发链未通过系统 CA、有效期和域名验证")
		}
	}
	return nil
}

func (s *Server) workerCertificateResult(_ http.ResponseWriter, r *http.Request) (any, error) {
	if _, e := workerIdentity(s.db, r); e != nil {
		return nil, e
	}
	var in protocol.CertificateResult
	if e := read(r, &in); e != nil {
		return nil, e
	}
	if len(in.Error) > 2048 || in.Error != "" && (in.KeyPEM != "" || in.ChainPEM != "") {
		return nil, problem(400, "签发结果字段冲突或错误信息过长")
	}
	encoded, _ := json.Marshal(in)
	digest := hash(string(encoded))
	var changed []string
	var c certRecord
	var accepted bool
	var invalid error
	err := transaction(s.db, func(tx *sql.Tx) error {
		job, status, recorded, e := assignedHTTPJob(tx, r, in.NodeID)
		if e != nil {
			return e
		}
		if status != "active" && recorded != "" && recorded == digest {
			return nil
		}
		if e = checkActiveJob(job, status); e != nil {
			return e
		}
		c, e = load[certRecord](tx, "certificate", job.CertificateID)
		if e != nil {
			return e
		}
		if !slices.Equal(c.Domains, job.Domains) || c.Challenge != "http-01" {
			return problem(409, "证书申请内容已变化")
		}
		if in.Error == "" {
			invalid = validateIssuedMaterial(job, in)
			if invalid != nil {
				in.Error = "Master 拒绝签发结果：" + invalid.Error()
			}
		} else if strings.Contains(in.Error, "-----BEGIN") || strings.Contains(strings.ToUpper(in.Error), "PRIVATE KEY") {
			in.Error = "Worker 签发失败，敏感错误内容已省略"
		}
		changed, e = clearJobChallenges(tx, job)
		if e != nil {
			return e
		}
		status = "failed"
		if in.Error != "" {
			c.Status, c.LastError, c.UpdatedAt = status, in.Error, time.Now().UTC()
			if e = put(tx, "certificate", c.ID, c); e != nil {
				return e
			}
		} else {
			c.ChainPEM, c.KeyPEM = in.ChainPEM, in.KeyPEM
			updated, e := installInTransaction(tx, &c)
			if e != nil {
				return e
			}
			changed = append(changed, updated...)
			status = "issued"
		}
		_, e = tx.Exec("UPDATE http01_jobs SET status=?,result=? WHERE id=?", status, digest, job.ID)
		accepted = e == nil
		return e
	})
	if err != nil {
		return nil, err
	}
	if accepted {
		s.wake(append(changed, in.NodeID)...)
		if in.Error == "" {
			s.publishIssuedSite(&c)
		} else {
			s.notice("cert:issue:"+c.ID, "renew_failed", "Worker 证书签发失败", c.Name+" "+c.LastError)
		}
	}
	return ok(), invalid
}

func (s *Server) expireHTTPJobs() {
	// Keep receipts long enough for replays after a restart without retaining old orders forever.
	_, _ = s.db.Exec("DELETE FROM http01_jobs WHERE status!='active' AND deadline<?", time.Now().Add(-7*24*time.Hour).Unix())
	rows, e := s.db.Query("SELECT id FROM http01_jobs WHERE status='active' AND deadline<=?", time.Now().Unix())
	if e != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			break
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		var c certRecord
		var changed []string
		err := transaction(s.db, func(tx *sql.Tx) error {
			job, node, status, _, e := readHTTPJob(tx, id)
			if e != nil || status != "active" {
				return e
			}
			c, e = load[certRecord](tx, "certificate", job.CertificateID)
			if e != nil {
				return e
			}
			changed, e = clearJobChallenges(tx, job)
			if e != nil {
				return e
			}
			changed = append(changed, node)
			c.Status, c.LastError, c.UpdatedAt = "failed", "Worker 签发任务超时，保留原证书", time.Now().UTC()
			if e = put(tx, "certificate", c.ID, c); e != nil {
				return e
			}
			_, e = tx.Exec("UPDATE http01_jobs SET status='expired' WHERE id=?", id)
			return e
		})
		if err == nil && c.ID != "" {
			s.wake(changed...)
			s.notice("cert:issue:"+c.ID, "renew_failed", "Worker 证书签发超时", c.Name)
		}
	}
}
func (s *Server) recordUnassignedHTTPFailure(cert string, cause error) {
	if errors.Is(cause, activeHTTPJob) {
		return
	}
	var c certRecord
	e := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		c, err = load[certRecord](tx, "certificate", cert)
		if err != nil {
			return err
		}
		var exists int
		err = tx.QueryRow("SELECT 1 FROM http01_jobs WHERE certificate=? AND status='active'", cert).Scan(&exists)
		if err == nil || c.Status == "cancelled" {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		c.Status, c.LastError, c.LastAttempt = "failed", cause.Error(), time.Now().UTC()
		c.UpdatedAt = c.LastAttempt
		return put(tx, "certificate", c.ID, c)
	})
	if e == nil && c.Status == "failed" {
		s.notice("cert:issue:"+cert, "renew_failed", "HTTP-01 签发未能分配", c.Name+" "+c.LastError)
	}
}
