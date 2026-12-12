package master

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"super-ngp/internal/protocol"
)

type siteTLSPlan struct {
	Fingerprint   [32]byte
	HTTPSPort     int
	HTTP2         bool
	RedirectHTTPS bool
}

func siteFingerprint(site protocol.Site) [32]byte {
	site.DraftVersion = ""
	data, _ := json.Marshal(site)
	return sha256.Sum256(data)
}

func (s *Server) issueSiteCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		HTTP01NodeIDs []string `json:"http01NodeIds"`
		Email         string   `json:"email"`
		Challenge     string   `json:"challenge"`
		DomainID      string   `json:"domainId"`
		Staging       bool     `json:"staging"`
		HTTPSPort     int      `json:"httpsPort"`
		HTTP2         *bool    `json:"http2"`
		RedirectHTTPS *bool    `json:"redirectHttps"`
	}
	if err := read(r, &request); err != nil {
		return nil, err
	}
	if request.Challenge == "" {
		request.Challenge = "http-01"
	}
	c := certRecord{ID: id(), SiteID: r.PathValue("id"), Status: "queued", AutoPublish: "pending", UpdatedAt: time.Now().UTC(),
		HTTP01NodeIDs: request.HTTP01NodeIDs, Email: request.Email, Challenge: request.Challenge, DomainID: request.DomainID, Staging: request.Staging}
	err := transaction(s.db, func(tx *sql.Tx) error {
		site, err := load[protocol.Site](tx, "site", c.SiteID)
		if err != nil {
			return err
		}
		if !site.Enabled || len(site.NodeIDs) == 0 {
			return problem(409, "请先启用站点并分配 Worker")
		}
		if request.HTTPSPort == 0 {
			request.HTTPSPort = site.HTTPSPort
			if request.HTTPSPort == 0 {
				request.HTTPSPort = 443
			}
		}
		http2, redirect := site.HTTP2, site.RedirectHTTPS
		if request.HTTP2 != nil {
			http2 = *request.HTTP2
		}
		if request.RedirectHTTPS != nil {
			redirect = *request.RedirectHTTPS
		}
		if request.HTTPSPort < 1 || request.HTTPSPort > 65535 || request.HTTPSPort == site.HTTPPort || redirect && site.HTTPPort == 0 {
			return problem(400, "HTTPS 端口须与 HTTP 不同，启用 HTTP 跳转须有 HTTP 监听")
		}
		for _, key := range site.NodeIDs {
			if err := guardMigration(tx, key); err != nil {
				return err
			}
			node, err := load[Node](tx, "node", key)
			if err != nil {
				return err
			}
			check, _, err := resolveSite(tx, site, key)
			if err != nil {
				return err
			}
			check.HTTP2 = http2
			if err := checkCapabilities(node, protocol.Snapshot{Sites: []protocol.Site{check}}); err != nil {
				return err
			}
		}
		if previous, err := load[string](tx, "site-tls-current", site.ID); err == nil {
			prior, err := load[certRecord](tx, "certificate", previous)
			if err != nil {
				return err
			}
			if prior.AutoPublish == "pending" && (prior.Status == "queued" || prior.Status == "issuing" || prior.Status == "issued") {
				return problem(409, "该服务已有自动申请任务，请查看签发进度")
			}
			if prior.AutoPublish == "pending" && prior.Status == "failed" {
				return problem(409, "请重试已有申请，或取消后重新申请")
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		c.Name, c.Domains = site.Name, uniqueCertificateNames(slices.Clone(site.Domains))
		if err := validateACMERequest(tx, &c); err != nil {
			return err
		}
		plan := siteTLSPlan{Fingerprint: siteFingerprint(site), HTTPSPort: request.HTTPSPort, HTTP2: http2, RedirectHTTPS: redirect}
		if c.Challenge == "http-01" {
			if err := beginHTTPJob(tx, &c); err != nil {
				return err
			}
		} else if err := put(tx, "certificate", c.ID, c); err != nil {
			return err
		}
		if err := put(tx, "site-tls-plan", c.ID, plan); err != nil {
			return err
		}
		return put(tx, "site-tls-current", site.ID, c.ID)
	})
	if err != nil {
		return nil, err
	}
	if c.Challenge == "http-01" {
		s.wake(c.IssuerWorkerID)
		return c.view(), nil
	}
	if err := s.queueIssue(c.ID); err != nil {
		return nil, err
	}
	c.Status = "issuing"
	return c.view(), nil
}

func (s *Server) cancelSiteTLS(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.issueMu.Lock()
	defer s.issueMu.Unlock()
	if s.issuing[id] {
		return nil, problem(409, "请等待正在执行的签发结束")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		c, err := load[certRecord](tx, "certificate", id)
		if err != nil {
			return err
		}
		if c.Challenge == "http-01" && c.Status == "issuing" {
			return problem(409, "请等待 Worker 签发完成或任务超时后取消")
		}
		if c.AutoPublish != "pending" || c.SiteID == "" || c.Status == "issued" {
			return problem(409, "当前申请无法取消")
		}
		c.AutoPublish, c.Status, c.UpdatedAt = "cancelled", "cancelled", time.Now().UTC()
		return put(tx, "certificate", id, c)
	})
	return ok(), err
}

func (s *Server) publishIssuedSite(c *certRecord) {
	if c.AutoPublish != "pending" || c.SiteID == "" {
		return
	}
	var changed []string
	err := transaction(s.db, func(tx *sql.Tx) error {
		stored, err := load[certRecord](tx, "certificate", c.ID)
		if err != nil {
			return err
		}
		if stored.AutoPublish != "pending" {
			*c = stored
			return nil
		}
		plan, err := load[siteTLSPlan](tx, "site-tls-plan", c.ID)
		if err != nil {
			return err
		}
		current, err := load[string](tx, "site-tls-current", c.SiteID)
		if err != nil || current != c.ID {
			return errors.New("站点的自动申请已替换，请手动绑定当前证书")
		}
		site, err := load[protocol.Site](tx, "site", c.SiteID)
		if err != nil || siteFingerprint(site) != plan.Fingerprint {
			return errors.New("申请期间站点配置已变更，请检查后手动绑定并发布")
		}
		site.HTTPSPort, site.HTTP2, site.RedirectHTTPS, site.CertificateID = plan.HTTPSPort, plan.HTTP2, plan.RedirectHTTPS, c.ID
		if err := put(tx, "site", site.ID, site); err != nil {
			return err
		}
		for _, id := range site.NodeIDs {
			if err := guardMigration(tx, id); err != nil {
				return err
			}
			node, err := load[Node](tx, "node", id)
			if err != nil {
				return err
			}
			added, err := buildSelected(tx, id, []string{site.ID})
			if err != nil {
				return err
			}
			snap := added
			if node.DesiredRevision != 0 {
				snap, err = revision(tx, id, node.DesiredRevision)
				if err != nil {
					return err
				}
				if err := mergePublishedSite(&snap, added); err != nil {
					return err
				}
			}
			if err := checkCapabilities(node, snap); err != nil {
				return err
			}
			if err := saveRevision(tx, &node, snap); err != nil {
				return err
			}
			changed = append(changed, id)
		}
		updated := *c
		updated.AutoPublish, updated.AutoPublishError = "published", ""
		return put(tx, "certificate", c.ID, updated)
	})
	if err != nil {
		failed := false
		saveErr := transaction(s.db, func(tx *sql.Tx) error {
			stored, e := load[certRecord](tx, "certificate", c.ID)
			if errors.Is(e, sql.ErrNoRows) {
				return nil
			}
			if e != nil {
				return e
			}
			if stored.AutoPublish != "pending" || stored.Status != "issued" {
				*c = stored
				return nil
			}
			stored.AutoPublish, stored.AutoPublishError = "failed", err.Error()
			*c, failed = stored, true
			return put(tx, "certificate", c.ID, stored)
		})
		if saveErr != nil {
			s.notice("auto-tls-store:"+c.ID, "deploy_failed", "证书发布状态保存失败", c.Name)
		}
		if failed {
			s.notice("auto-tls:"+c.ID, "deploy_failed", "证书已签发，站点自动发布失败", c.Name+" "+c.AutoPublishError)
		}
		return
	}
	if len(changed) != 0 {
		c.AutoPublish, c.AutoPublishError = "published", ""
		s.wake(changed...)
	}
}

func mergePublishedSite(snap *protocol.Snapshot, added protocol.Snapshot) error {
	if len(added.Sites) != 1 {
		return errors.New("未找到要启用 HTTPS 的站点")
	}
	site := added.Sites[0]
	usedByOtherSites := make(map[string]bool)
	for _, other := range snap.Sites {
		if other.ID != site.ID {
			for _, route := range other.Routes {
				usedByOtherSites[route.UpstreamID] = true
			}
		}
	}
	for _, upstream := range added.Upstreams {
		idx := slices.IndexFunc(snap.Upstreams, func(u protocol.Upstream) bool { return u.ID == upstream.ID })
		if idx < 0 {
			snap.Upstreams = append(snap.Upstreams, upstream)
		} else if usedByOtherSites[upstream.ID] && !reflect.DeepEqual(snap.Upstreams[idx], upstream) {
			return errors.New("上游组有未发布的变更，且正在供其他站点使用，请先核对并手动发布")
		} else {
			snap.Upstreams[idx] = upstream
		}
	}
	for _, policy := range added.AccessPolicies {
		index := slices.IndexFunc(snap.AccessPolicies, func(old protocol.AccessPolicy) bool { return old.ID == policy.ID })
		if index < 0 {
			snap.AccessPolicies = append(snap.AccessPolicies, policy)
			continue
		}
		if !reflect.DeepEqual(snap.AccessPolicies[index], policy) {
			for _, other := range snap.Sites {
				if other.ID != site.ID && slices.Contains(other.AccessPolicyIDs(), policy.ID) {
					return errors.New("访问控制策略组有未发布的变更，且正在供其他站点使用，请先手动发布")
				}
			}
			snap.AccessPolicies[index] = policy
		}
	}
	idx := slices.IndexFunc(snap.Sites, func(s protocol.Site) bool { return s.ID == site.ID })
	if idx < 0 {
		snap.Sites = append(snap.Sites, site)
	} else {
		snap.Sites[idx] = site
	}
	usedUpstreams, usedCertificates := make(map[string]bool), make(map[string]bool)
	for _, site := range snap.Sites {
		if site.HTTPSPort != 0 {
			usedCertificates[site.CertificateID] = true
		}
		for _, route := range site.Routes {
			usedUpstreams[route.UpstreamID] = true
		}
	}
	snap.Upstreams = slices.DeleteFunc(snap.Upstreams, func(u protocol.Upstream) bool { return !usedUpstreams[u.ID] })
	snap.Certificates = append(snap.Certificates, added.Certificates...)
	snap.Certificates = slices.DeleteFunc(snap.Certificates, func(c protocol.Certificate) bool { return !usedCertificates[c.ID] })
	pruneAccessPolicies(snap)
	_, err := validateRendered(*snap)
	return err
}
