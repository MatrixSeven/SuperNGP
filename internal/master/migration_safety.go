package master

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

type migrationDomainRule struct {
	protocol.BlockedSource
	Matched bool `json:"matched"`
}

func (s *Server) listMigrations(_ http.ResponseWriter, _ *http.Request) (any, error) {
	var rows []migration
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		rows, err = list[migration](tx, "migration")
		if err != nil {
			return err
		}
		for i := range rows {
			if err := migrationReceipts(tx, &rows[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return rows, err
}

// Receipts are projections, never persisted as a substitute for a fresh check.
func migrationReceipts(db queryer, m *migration) error {
	if !activeMigration(*m) && m.Status != "committed" && m.RetirementRevision == 0 {
		return nil
	}
	src, err := load[Node](db, "node", m.SourceID)
	if err != nil {
		return err
	}
	if m.RetirementRevision != 0 {
		if src.AppliedRevision >= m.RetirementRevision {
			applied, err := revision(db, src.ID, src.AppliedRevision)
			if err != nil {
				return err
			}
			m.SourceConfirmed = !slices.ContainsFunc(applied.Sites, func(site protocol.Site) bool {
				return slices.Contains(m.SiteIDs, site.ID)
			})
		}
		return nil
	}
	dst, err := load[Node](db, "node", m.TargetID)
	if err != nil {
		return err
	}
	var applied protocol.Snapshot
	if dst.AppliedRevision > 0 {
		applied, err = revision(db, dst.ID, dst.AppliedRevision)
		if err != nil {
			return err
		}
	}
	m.DomainRules, err = migrationRules(db, src, *m, applied)
	return err
}

func ruleApplies(snap protocol.Snapshot, rule protocol.BlockedSource) bool {
	if rule.Domain == "" || rule.SiteID == "" || slices.Contains(snap.BlacklistExemptHosts, rule.Domain) {
		return false
	}
	return slices.ContainsFunc(snap.Sites, func(site protocol.Site) bool {
		if site.ID != rule.SiteID || !site.Enabled || !worker.BlacklistCovers(site.Domains, rule.Domain) {
			return false
		}
		if len(site.DisabledDomains) == 0 {
			return true
		}
		if strings.HasPrefix(rule.Domain, "*.") {
			// The wildcard blacklist map also guards explicitly enabled names
			// beneath a disabled wildcard on this same virtual host.
			return slices.ContainsFunc(site.Domains, func(name string) bool {
				return !slices.Contains(site.DisabledDomains, name) && (name == rule.Domain || strings.HasSuffix(name, rule.Domain[1:]))
			})
		}
		// The domain enable/disable map prefers exact names, then the
		// longest matching wildcard, just like host metric attribution.
		names := make(map[string]bool, len(site.Domains))
		for _, name := range site.Domains {
			names[name] = true
		}
		return !slices.Contains(site.DisabledDomains, protocol.ConfiguredHost(names, rule.Domain))
	})
}

// Only the source receipt proves a rule was deployed. Rule records are consulted
// solely for expiry, never for their potentially edited scope or address.
func migrationRules(db queryer, src Node, m migration, target protocol.Snapshot) ([]migrationDomainRule, error) {
	if src.AppliedRevision == 0 {
		return nil, nil
	}
	source, err := revision(db, src.ID, src.AppliedRevision)
	if err != nil {
		return nil, err
	}
	// A recreated rule can have a new ID without changing enforcement.
	have := make(map[[3]string]bool, len(target.BlockedSources))
	for _, rule := range target.BlockedSources {
		have[[3]string{rule.SiteID, rule.Domain, rule.CIDR}] = true
	}
	var rows []migrationDomainRule
	now := time.Now()
	for _, rule := range source.BlockedSources {
		if !slices.Contains(m.SiteIDs, rule.SiteID) || !ruleApplies(source, rule) {
			continue
		}
		meta, err := load[blacklistRule](db, blacklistKind, rule.ID)
		if errors.Is(err, sql.ErrNoRows) {
			meta, err = load[blacklistRule](db, blacklistRemovedKind, rule.ID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if meta.Expired || meta.ExpiresAt != nil && !meta.ExpiresAt.After(now) {
			continue
		}
		matched := have[[3]string{rule.SiteID, rule.Domain, rule.CIDR}] && ruleApplies(target, rule)
		rows = append(rows, migrationDomainRule{rule, matched})
	}
	return rows, nil
}

func stageMigrationRules(db queryer, src Node, m migration, target *protocol.Snapshot, protected []string) error {
	rules, err := migrationRules(db, src, m, *target)
	if err != nil || len(rules) == 0 {
		return err
	}
	have := blacklistReceipts(*target)
	exempt := slices.Concat(target.BlacklistExemptHosts, protected)
	slices.Sort(exempt)
	target.BlacklistExemptHosts = slices.Compact(exempt)
	for _, r := range rules {
		if !ruleApplies(*target, r.BlockedSource) {
			return problem(409, "目标无法承接来源域名 %s 的封禁规则，请先核对启用域名和豁免范围", r.Domain)
		}
		if r.Matched {
			continue
		}
		if existing, ok := have[r.ID]; ok {
			if existing != r.BlockedSource {
				return problem(409, "目标已有内容不同的域名封禁规则 %s，请先核对名单", r.Domain)
			}
			continue
		}
		target.BlockedSources = append(target.BlockedSources, r.BlockedSource)
	}
	slices.SortFunc(target.BlockedSources, func(a, b protocol.BlockedSource) int { return strings.Compare(a.ID, b.ID) })
	return nil
}

func requireMigrationRules(db queryer, src Node, m migration, target protocol.Snapshot) error {
	rules, err := migrationRules(db, src, m, target)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if !rule.Matched {
			return problem(409, "目标生效版本缺少来源域名 %s 的封禁规则 %s，请补齐并重新验证", rule.Domain, rule.CIDR)
		}
	}
	return nil
}

func checkMigrationProbe(db queryer, m migration) (Node, protocol.Snapshot, error) {
	if m.Status == "committed" {
		return checkCommitted(db, m, true)
	}
	return checkStaged(db, m)
}

// The source stays frozen across DNS propagation, while the destination can
// receive independent updates. Compare only the services that were moved.
func checkCommitted(db queryer, m migration, reverify bool) (Node, protocol.Snapshot, error) {
	var current protocol.Snapshot
	dst, err := activeNode(db, m.TargetID)
	if err != nil {
		return dst, current, err
	}
	if dst.recovering() || nodeStatus(dst).Status != "online" || dst.AppliedRevision == 0 ||
		dst.AppliedRevision != dst.DesiredRevision || dst.ApplyError != "" {
		return dst, current, problem(409, "目标节点运行配置尚未确认")
	}
	if dst.Address == "" || !reverify && (m.VerifiedAt.IsZero() || dst.Address != m.VerifiedAddress) {
		return dst, current, problem(409, "目标探测地址已变化或上次验证未完成，请重新验证")
	}
	current, err = revision(db, dst.ID, dst.AppliedRevision)
	if err != nil {
		return dst, current, err
	}
	verified, err := revision(db, dst.ID, m.TargetRevision)
	if err != nil {
		return dst, current, err
	}
	src, err := load[Node](db, "node", m.SourceID)
	if err != nil {
		return dst, current, err
	}
	if err = requireMigrationRules(db, src, m, current); err != nil {
		return dst, current, err
	}
	for _, site := range verified.Sites {
		if !site.Enabled || !slices.Contains(m.SiteIDs, site.ID) {
			continue
		}
		after := siteProjection(current, site.ID)
		if len(after.Sites) == 0 || !carriesMigration(site, after.Sites[0]) {
			return dst, current, problem(409, "目标已不再承接服务 %s 的入口或路由，请先恢复配置并重新验证", site.Name)
		}
		if _, err = snapshotCertificates(after); err != nil {
			return dst, current, err
		}
		// Rotating to a valid certificate is safe without a second probe.
		before := siteProjection(verified, site.ID)
		before.Certificates, after.Certificates = nil, nil
		before.Sites[0].CertificateID, after.Sites[0].CertificateID = "", ""
		if !reverify && !sameRuntimeConfig(before, after) {
			return dst, current, problem(409, "目标服务 %s 的运行配置已变化，请重新验证", site.Name)
		}
	}
	return dst, current, nil
}

func carriesMigration(before, after protocol.Site) bool {
	if !after.Enabled || before.HTTPPort != 0 && before.HTTPPort != after.HTTPPort ||
		before.HTTPSPort != 0 && before.HTTPSPort != after.HTTPSPort ||
		before.DefaultHTTP && !after.DefaultHTTP || before.DefaultHTTPS && !after.DefaultHTTPS ||
		before.HTTPPort != 0 && before.HTTPListenIPv6() && !after.HTTPListenIPv6() ||
		before.HTTPSPort != 0 && before.IPv6 && !after.IPv6 {
		return false
	}
	for _, name := range before.ServerNamePatterns {
		if !slices.Contains(after.ServerNamePatterns, name) {
			return false
		}
	}
	for _, host := range before.Domains {
		if !slices.Contains(before.DisabledDomains, host) && (!slices.Contains(after.Domains, host) || slices.Contains(after.DisabledDomains, host)) {
			return false
		}
	}
	for _, route := range before.Routes {
		if !slices.ContainsFunc(after.Routes, func(v protocol.Route) bool {
			return v.Path == route.Path && (v.Match == "exact") == (route.Match == "exact")
		}) {
			return false
		}
	}
	return true
}
