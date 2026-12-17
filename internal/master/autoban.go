package master

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

type autoBanConfig struct {
	protocol.AutoBanPolicy
	Protected []string `json:"protected,omitempty"`
}

type autoBanEvent struct {
	protocol.AutoBanHit
	NodeID string `json:"nodeId"`
	State  string `json:"state"`
}

func loadAutoBan(db queryer) (autoBanConfig, error) {
	cfg, err := load[autoBanConfig](db, "system", "auto-ban")
	if errors.Is(err, sql.ErrNoRows) {
		cfg.Mode = "off"
		cfg.Exempt, cfg.Rules = []string{}, []protocol.AutoBanRule{}
		return cfg, nil
	}
	return cfg, err
}

func autoBanEvents(db queryer) ([]autoBanEvent, error) {
	events, err := load[[]autoBanEvent](db, "system", "auto-ban-events")
	if errors.Is(err, sql.ErrNoRows) {
		return []autoBanEvent{}, nil
	}
	return events, err
}

func (s *Server) getAutoBan(_ http.ResponseWriter, _ *http.Request) (any, error) {
	cfg, err := loadAutoBan(s.db)
	if err != nil {
		return nil, err
	}
	events, err := autoBanEvents(s.db)
	if err != nil {
		return nil, err
	}
	return map[string]any{"policy": cfg.AutoBanPolicy, "events": events}, nil
}

func (s *Server) saveAutoBan(_ http.ResponseWriter, r *http.Request) (any, error) {
	cfg := autoBanConfig{Protected: s.controlHosts(r)}
	if err := read(r, &cfg.AutoBanPolicy); err != nil {
		return nil, err
	}
	cfg.SiteProxies, cfg.ExemptHosts = nil, nil
	if cfg.Mode != "off" && cfg.Mode != "observe" && cfg.Mode != "block" {
		return nil, problem(400, "请选择关闭、仅观察或自动封禁")
	}
	// Turning enforcement off must work even after the site has been
	// removed or the operator changed its trusted proxy settings.
	if cfg.Mode == "off" {
		err := transaction(s.db, func(tx *sql.Tx) error {
			previous, err := loadAutoBan(tx)
			if err != nil {
				return err
			}
			cfg = previous
			cfg.Mode = "off"
			return storeAutoBan(tx, cfg)
		})
		return cfg.AutoBanPolicy, err
	}
	if len(cfg.Rules) > 32 || len(cfg.Rules) == 0 || len(cfg.Exempt) > 64 {
		return nil, problem(400, "启用时需要 1–32 条规则，最多 64 个豁免 IP 或网段")
	}
	for i, cidr := range cfg.Exempt {
		entry, err := worker.NormalizeAccessEntry(protocol.AccessEntry{CIDR: cidr})
		if err != nil {
			return nil, problem(400, "豁免地址无效：%s", err)
		}
		cfg.Exempt[i] = entry.CIDR
	}
	cfg.Since = time.Now().Unix() + 1
	err := transaction(s.db, func(tx *sql.Tx) error {
		for i := range cfg.Rules {
			rule := &cfg.Rules[i]
			rule.ID = id()
			rule.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rule.Domain), "."))
			rule.Path = strings.TrimSpace(rule.Path)
			if !strings.HasPrefix(rule.Path, "/") || len(rule.Path) > 160 || strings.ContainsAny(rule.Path, "?# \r\n\t") || strings.HasPrefix(rule.Path, "/.well-known/acme-challenge") {
				return problem(400, "第 %d 条路径须以 / 开头，不能包含查询参数或证书验证路径", i+1)
			}
			switch rule.Scan {
			case "":
				slices.Sort(rule.Codes)
				rule.Codes = slices.Compact(rule.Codes)
				if len(rule.Codes) < 1 || len(rule.Codes) > 10 || rule.Codes[0] < 400 || rule.Codes[len(rule.Codes)-1] > 499 {
					return problem(400, "第 %d 条请选择 1–10 个 4xx 状态码", i+1)
				}
			case protocol.SensitiveScan, protocol.MissingScan:
				if rule.Threshold > protocol.MaxScanPaths || len(rule.Codes) != 0 || rule.Path != "/" {
					return problem(400, "第 %d 条扫描规则按 3–32 个不同路径计数，使用内置路径与状态码", i+1)
				}
			default:
				return problem(400, "第 %d 条扫描类型无效", i+1)
			}
			if rule.Window < 30 || rule.Window > 3600 || rule.Threshold < 3 || rule.Threshold > 100000 || rule.Minutes < 1 || rule.Minutes > 10080 {
				return problem(400, "第 %d 条需设置 30–3600 秒内 3–100000 次，封禁 1–10080 分钟", i+1)
			}
			switch rule.Scope {
			case "nodes", "global":
				if rule.SiteID != "" || rule.Domain != "" || rule.Source != "" || (rule.Scope == "nodes") != (len(rule.NodeIDs) > 0) {
					return problem(400, "第 %d 条作用范围不匹配。指定机器时须选择至少一台机器，不能同时指定域名", i+1)
				}
				target := blacklistRule{NodeIDs: rule.NodeIDs}
				if err := validateBlacklistScope(tx, &target, nil); err != nil {
					return err
				}
				rule.NodeIDs = target.NodeIDs
				continue
			case "", "domain":
				rule.Scope = "domain"
				if len(rule.NodeIDs) != 0 || !domainOK(rule.Domain, false) || slices.Contains(cfg.Protected, rule.Domain) {
					return problem(400, "第 %d 条须指定控制台以外的具体域名，不能同时选择机器", i+1)
				}
				if rule.Path == "/" && rule.Scan == "" {
					return problem(400, "第 %d 条域名规则须填写具体路径前缀", i+1)
				}
			default:
				return problem(400, "第 %d 条作用范围无效", i+1)
			}
			site, err := load[protocol.Site](tx, "site", rule.SiteID)
			if errors.Is(err, sql.ErrNoRows) || err == nil && !worker.BlacklistCovers(site.Domains, rule.Domain) {
				return problem(400, "第 %d 条域名未绑定到所选服务", i+1)
			}
			if err != nil {
				return err
			}
			if !autoBanSource(site, rule.Source) {
				return problem(400, "第 %d 条来源与服务不匹配。经过 CDN 或代理时请先为服务配置可信代理和真实 IP 请求头", i+1)
			}
		}
		return storeAutoBan(tx, cfg)
	})
	return cfg.AutoBanPolicy, err
}

func storeAutoBan(tx *sql.Tx, cfg autoBanConfig) error {
	if err := put(tx, "system", "auto-ban", cfg); err != nil {
		return err
	}
	return put(tx, "system", "auto-ban-events", []autoBanEvent{})
}

func autoBanSource(site protocol.Site, source string) bool {
	proxied := site.IPAccess != nil && site.IPAccess.SourceHeader != "" && len(site.IPAccess.TrustedProxies) != 0
	return source == "direct" && !proxied || source == "proxy" && proxied
}

// Use the actual installed revision. A draft changing proxy trust or moving
// a domain must not change which clients can trigger a ban.
func workerAutoBan(db queryer, node Node, known string) (*protocol.AutoBanPolicy, string, error) {
	if node.AppliedRevision == 0 || node.recovering() || node.DetachPending || !slices.Contains(node.Capabilities, protocol.AutoBanCapability) {
		return nil, "", nil
	}
	cfg, err := loadAutoBan(db)
	if err != nil || cfg.Mode == "off" || len(cfg.Rules) == 0 {
		return nil, "", err
	}
	// Saving a policy rotates all rule IDs. On unchanged heartbeats we can
	// skip reading the entire Nginx snapshot and sending the rules again.
	tag := fmt.Sprintf("%s/%d", cfg.Rules[0].ID, node.AppliedRevision)
	// Older agents must never interpret a scan preset as a broad prefix rule.
	if !slices.Contains(node.Capabilities, protocol.ScanCapability) {
		cfg.Rules = slices.DeleteFunc(cfg.Rules, func(r protocol.AutoBanRule) bool { return r.Scan != "" })
		if len(cfg.Rules) == 0 {
			return nil, "", nil
		}
	} else {
		tag += "/scan"
	}
	if known == tag {
		return nil, tag, nil
	}
	snap, err := revision(db, node.ID, node.AppliedRevision)
	if err != nil || !snap.LogPolicy.Enabled {
		return nil, tag, err
	}
	p := cfg.AutoBanPolicy
	p.Rules = nil
	if slices.Contains(node.Capabilities, protocol.AutoBanScopeCapability) {
		for _, rule := range cfg.Rules {
			if rule.Scope == "global" || rule.Scope == "nodes" && slices.Contains(rule.NodeIDs, node.ID) {
				rule.NodeIDs = nil // Only the Master needs the target list.
				p.Rules = append(p.Rules, rule)
			}
		}
	}
	wide := len(p.Rules) > 0
	if wide {
		p.SiteProxies = make(map[string]bool, len(snap.Sites))
		p.ExemptHosts = slices.Concat(cfg.Protected, snap.BlacklistExemptHosts)
	}
	for _, site := range snap.Sites {
		if !site.Enabled {
			continue
		}
		if wide {
			p.SiteProxies[site.ID] = autoBanSource(site, "proxy")
		}
		before := len(p.Rules)
		for _, rule := range cfg.Rules {
			if rule.SiteID == site.ID && worker.BlacklistCovers(site.Domains, rule.Domain) &&
				!worker.BlacklistCovers(site.DisabledDomains, rule.Domain) && !slices.Contains(snap.BlacklistExemptHosts, rule.Domain) &&
				autoBanSource(site, rule.Source) {
				p.Rules = append(p.Rules, rule)
			}
		}
		if (wide || len(p.Rules) > before) && site.IPAccess != nil {
			for _, value := range site.IPAccess.TrustedProxies {
				entry, err := worker.NormalizeAccessEntry(protocol.AccessEntry{CIDR: value})
				if err != nil {
					return nil, "", err
				}
				p.Exempt = append(p.Exempt, entry.CIDR)
			}
		}
	}
	if len(p.Rules) == 0 {
		return nil, tag, nil
	}
	if wide {
		// Many sites on one machine can share the same CDN ranges.
		slices.Sort(p.Exempt)
		p.Exempt = slices.Compact(p.Exempt)
	}
	return &p, tag, nil
}

func recordAutoBans(tx *sql.Tx, node Node, hits []protocol.AutoBanHit) error {
	p, _, err := workerAutoBan(tx, node, "")
	if err != nil || p == nil {
		return err
	}
	events, err := autoBanEvents(tx)
	if err != nil {
		return err
	}
	now := node.LastSeen.Unix()
	eligible := p.ClientFilter()
	for _, hit := range hits {
		ip, err := netip.ParseAddr(hit.Client)
		if err != nil || ip.Is4In6() || !eligible(ip) || hit.Revision != node.AppliedRevision ||
			hit.Started < p.Since || hit.At < hit.Started || hit.At > now+5 || hit.At < now-180 ||
			!slices.ContainsFunc(p.Rules, func(rule protocol.AutoBanRule) bool {
				return rule.ID == hit.RuleID && hit.At-hit.Started < rule.Window
			}) {
			continue
		}
		hit.Client = ip.String()
		state := "observed"
		if p.Mode == "block" {
			state = "pending"
		}
		events = append(events, autoBanEvent{hit, node.ID, state})
	}
	return put(tx, "system", "auto-ban-events", events[max(0, len(events)-128):])
}

// Keep a complete failure window (up to one hour) plus late reports. The
// audit remains available independently. Do not discard pending revocations,
// including when an offline Worker still has an old rule applied.
const releasedAutoBan = `kind='blacklist-removed' AND json_extract(CAST(body AS TEXT),'$.automatic')=1`

func pruneAutoBans(tx *sql.Tx, cutoff string) error {
	_, err := tx.Exec(`DELETE FROM objects WHERE `+releasedAutoBan+`
		AND json_extract(CAST(body AS TEXT),'$.updatedAt') < ?
		AND id NOT IN (SELECT id FROM objects WHERE kind=?)
		AND id NOT IN (
			SELECT json_extract(block.value,'$.id') FROM objects n
			JOIN revisions r ON r.worker=n.id AND r.id IN (
				json_extract(CAST(n.body AS TEXT),'$.desiredRevision'), json_extract(CAST(n.body AS TEXT),'$.appliedRevision'))
			JOIN json_each(CAST(r.body AS TEXT),'$.blockedSources') block
			WHERE n.kind='node' AND json_extract(CAST(n.body AS TEXT),'$.retiredAt') IS NULL
		)`, cutoff, blacklistExpiryKind)
	return err
}

// Called once per maintenance pass, inside the same transaction as expiry.
// Colliding drafts stay drafts. A manual release invalidates any earlier window.
func (s *Server) newAutoBans(tx *sql.Tx, rules []blacklistRule, now time.Time) ([]blacklistRule, []string, error) {
	since := now.Add(-70 * time.Minute).UTC().Format(time.RFC3339Nano)
	if err := pruneAutoBans(tx, since); err != nil {
		return nil, nil, err
	}
	var retry []blacklistRule
	for _, rule := range rules {
		if rule.Automatic && len(rule.PendingNodes) > 0 && rule.ExpiresAt != nil && rule.ExpiresAt.After(now) {
			retry = append(retry, rule)
		}
	}
	cfg, err := loadAutoBan(tx)
	if err != nil || cfg.Mode != "block" {
		return retry, cfg.Protected, err
	}
	events, err := autoBanEvents(tx)
	if err != nil || !slices.ContainsFunc(events, func(event autoBanEvent) bool { return event.State == "pending" }) {
		return retry, cfg.Protected, err
	}
	type scope struct{ site, domain, cidr, node string }
	seen := make(map[scope]bool)
	active := 0
	for _, rule := range rules {
		if len(rule.NodeIDs) == 0 {
			seen[scope{rule.SiteID, rule.Domain, rule.CIDR, ""}] = true
		}
		for _, node := range rule.NodeIDs {
			seen[scope{cidr: rule.CIDR, node: node}] = true
		}
		if rule.Automatic {
			active++
		}
	}
	released, err := queryJSON[blacklistRule](tx, `SELECT body FROM objects WHERE `+releasedAutoBan+`
		AND json_extract(CAST(body AS TEXT),'$.updatedAt') >= ?`, since)
	if err != nil {
		return nil, nil, err
	}
	cutoff := make(map[scope]int64)
	for _, rule := range released {
		at, _ := time.Parse(time.RFC3339Nano, rule.UpdatedAt)
		key := scope{site: rule.SiteID, domain: rule.Domain, cidr: rule.CIDR}
		if len(rule.NodeIDs) == 1 {
			key.node = rule.NodeIDs[0]
		}
		cutoff[key] = max(cutoff[key], at.Unix())
	}
	var added []blacklistRule
	eligible := cfg.ClientFilter()
	for i := range events {
		ev := &events[i]
		if ev.State != "pending" {
			continue
		}
		ev.State = "skipped"
		idx := slices.IndexFunc(cfg.Rules, func(rule protocol.AutoBanRule) bool { return rule.ID == ev.RuleID })
		if idx < 0 || ev.At < now.Unix()-180 {
			continue
		}
		p := cfg.Rules[idx]
		ip, err := netip.ParseAddr(ev.Client)
		if err != nil || !eligible(ip) {
			continue
		}
		key := scope{site: p.SiteID, domain: p.Domain, cidr: netip.PrefixFrom(ip, ip.BitLen()).String()}
		if p.Scope == "nodes" || p.Scope == "global" {
			if ev.NodeID == "" || seen[scope{cidr: key.cidr}] {
				continue
			}
			key.node = ev.NodeID
		}
		if seen[key] || ev.Started <= cutoff[key] {
			continue
		}
		if active >= 512 || len(added) >= 32 {
			ev.State = "limited"
			continue
		}
		until := now.Add(time.Duration(p.Minutes) * time.Minute).UTC()
		reason := fmt.Sprintf("%s %v · %d 秒内 %d 次", p.Path, p.Codes, p.Window, p.Threshold)
		if p.Scan != "" {
			name := "404 扫描"
			if p.Scan == protocol.SensitiveScan {
				name = "敏感文件探测"
			}
			reason = fmt.Sprintf("%s · %d 秒内 %d 个不同路径", name, p.Window, p.Threshold)
		}
		rule := blacklistRule{
			BlockedSource: protocol.BlockedSource{ID: id(), CIDR: key.cidr, SiteID: key.site, Domain: key.domain},
			Automatic:     true, UpdatedAt: now.UTC().Format(time.RFC3339Nano), ExpiresAt: &until,
			Note: fmt.Sprintf("自动封禁 · %s · %d 分钟", reason, p.Minutes),
		}
		if key.node != "" {
			rule.NodeIDs = []string{key.node}
		}
		if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
			return nil, nil, err
		}
		seen[key] = true
		ev.State = "created"
		added = append(added, rule)
		active++
	}
	if err := put(tx, "system", "auto-ban-events", events); err != nil {
		return nil, nil, err
	}
	return append(retry, added...), cfg.Protected, s.recordBlacklistAudit(tx, "auto", "system", "", added)
}

func (s *Server) releaseAutoBan(_ http.ResponseWriter, r *http.Request) (any, error) {
	revisions, err := s.updateTemporaryBans(time.Now(), r.PathValue("id"))
	return map[string]any{"revisions": revisions}, err
}
