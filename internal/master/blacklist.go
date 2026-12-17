package master

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

const blacklistKind = "blacklist"
const blacklistRemovedKind = "blacklist-removed"

type blacklistRule struct {
	protocol.BlockedSource
	Automatic    bool       `json:"automatic,omitempty"`
	PendingNodes []string   `json:"pendingNodes,omitempty"`
	Note         string     `json:"note,omitempty"`
	NodeIDs      []string   `json:"nodeIds,omitempty"`
	UpdatedAt    string     `json:"updatedAt"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	Expired      bool       `json:"expired,omitempty"`
}

type blacklistNodeState struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type blacklistRow struct {
	blacklistRule
	Nodes   map[string]blacklistNodeState `json:"nodes"`
	Deleted bool                          `json:"deleted,omitempty"`
	Hits24h int64                         `json:"hits24h"`
}

type blacklistMachine struct {
	State           string `json:"state"`
	DesiredRevision int64  `json:"desiredRevision"`
	AppliedRevision int64  `json:"appliedRevision"`
	DraftCount      int    `json:"draftCount"`
	AppliedCount    int    `json:"appliedCount"`
	Added           int    `json:"added"`
	Removed         int    `json:"removed"`
	Changed         int    `json:"changed"`
	Error           string `json:"error,omitempty"`
	BlockedReason   string `json:"blockedReason,omitempty"`
}

func (s *Server) blacklistRoutes() {
	s.conditionalRoute("GET /api/blacklist/auto", s.getAutoBan)
	s.route("PUT /api/blacklist/auto", true, s.saveAutoBan)
	s.route("POST /api/blacklist/auto/{id}/release", true, s.releaseAutoBan)
	s.conditionalRoute("GET /api/blacklist", s.listBlacklist)
	s.route("POST /api/blacklist", true, s.saveBlacklist)
	s.route("PUT /api/blacklist/{id}", true, s.saveBlacklist)
	s.route("DELETE /api/blacklist/{id}", true, s.deleteBlacklist)
	s.route("POST /api/blacklist/publish", true, s.publishBlacklist)
	s.route("POST /api/blacklist/batch-delete", true, s.batchDeleteBlacklist)
	s.route("POST /api/blacklist/batch-restore", true, s.restoreBlacklist)
	s.route("POST /api/blacklist/batch-extend", true, s.extendBlacklist)
	s.route("POST /api/blacklist/batch-scope", true, s.changeBlacklistScope)
	s.route("POST /api/blacklist/import/preview", true, s.previewBlacklistImport)
	s.conditionalRoute("GET /api/blacklist/audit", s.listBlacklistAudit)
	s.conditionalRoute("GET /api/blacklist/settings", func(http.ResponseWriter, *http.Request) (any, error) {
		return loadBlacklistSettings(s.db)
	})
	s.route("PUT /api/blacklist/settings", true, s.saveBlacklistSettings)
}

func (s *Server) controlHosts(r *http.Request) []string {
	u, err := url.Parse(s.baseURL(r))
	if err != nil {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !domainOK(host, false) {
		return nil
	}
	return []string{host}
}

func hasBlacklistDomain(snap protocol.Snapshot, rule blacklistRule) bool {
	return slices.ContainsFunc(snap.Sites, func(site protocol.Site) bool {
		return site.Enabled && site.ID == rule.SiteID && worker.BlacklistCovers(site.Domains, rule.Domain)
	})
}

func blacklistTarget(node string, snap protocol.Snapshot, rule blacklistRule) bool {
	if rule.Expired {
		return false
	}
	if rule.SiteID == "" {
		return len(rule.NodeIDs) == 0 || slices.Contains(rule.NodeIDs, node)
	}
	return hasBlacklistDomain(snap, rule)
}

func blacklistReceipts(snap protocol.Snapshot) map[string]protocol.BlockedSource {
	result := make(map[string]protocol.BlockedSource, len(snap.BlockedSources))
	for _, rule := range snap.BlockedSources {
		result[rule.ID] = rule
	}
	return result
}

func (s *Server) listBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	rows := []blacklistRow{}
	machines := map[string]blacklistMachine{}
	protected := s.controlHosts(r)
	var settings blacklistSettings
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		settings, err = loadBlacklistSettings(tx)
		if err != nil {
			return err
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		known := make(map[string]int)
		for _, rule := range rules {
			known[rule.ID] = len(rows)
			rows = append(rows, blacklistRow{blacklistRule: rule, Nodes: make(map[string]blacklistNodeState)})
		}
		removed, err := list[blacklistRule](tx, blacklistRemovedKind)
		if err != nil {
			return err
		}
		tag, err := banTag(tx)
		if err != nil {
			return err
		}
		removedByID := make(map[string]blacklistRule, len(removed))
		for _, rule := range removed {
			removedByID[rule.ID] = rule
			if rule.Expired {
				known[rule.ID] = len(rows)
				rows = append(rows, blacklistRow{blacklistRule: rule, Nodes: make(map[string]blacklistNodeState), Deleted: true})
			}
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if node.RetiredAt != nil || node.DetachPending || node.LastSeen.IsZero() && node.DesiredRevision == 0 {
				continue
			}
			desired, applied, err := revisionsForNode(tx, node)
			if err != nil {
				return err
			}
			machine, _, err := prepareBlacklist(tx, node, desired, applied, rules, protected)
			if err != nil {
				return err
			}
			machines[node.ID] = machine
			// Out-of-sync Workers can still serve a deleted rule until the
			// revocation is acknowledged. Keep it visible with its receipt.
			for _, rule := range slices.Concat(desired.BlockedSources, applied.BlockedSources) {
				if _, exists := known[rule.ID]; !exists {
					known[rule.ID] = len(rows)
					removed := removedByID[rule.ID]
					removed.BlockedSource = rule
					rows = append(rows, blacklistRow{blacklistRule: removed, Nodes: make(map[string]blacklistNodeState), Deleted: true})
				}
			}
			pending := blacklistNodeState{State: "queued"}
			if node.DesiredRevision != 0 && node.AttemptedRevision == node.DesiredRevision && node.ApplyError != "" {
				pending = blacklistNodeState{State: "failed", Error: node.ApplyError}
			}
			desiredByID, appliedByID := blacklistReceipts(desired), blacklistReceipts(applied)
			for i := range rows {
				row := &rows[i]
				want := desiredByID[row.ID]
				have := appliedByID[row.ID]
				target := !row.Deleted && blacklistTarget(node.ID, desired, row.blacklistRule)
				switch {
				case target && row.Automatic && row.ExpiresAt != nil && dynamicBansEnabled(node) && want.ID == "":
					state := "queued"
					if node.DynamicBanTag == dynamicTag(tag, node) && blacklistTarget(node.ID, applied, row.blacklistRule) {
						state = "applied"
					}
					row.Nodes[node.ID] = blacklistNodeState{State: state}
				case want.ID == "" && have.ID != "" && (row.Deleted || !target):
					state := pending
					if state.State == "queued" {
						state.State = "removing"
					}
					row.Nodes[node.ID] = state
				case target && want == row.BlockedSource && have == want:
					row.Nodes[node.ID] = blacklistNodeState{State: "applied"}
				case !target && want.ID != "":
					row.Nodes[node.ID] = blacklistNodeState{State: "revoke"}
				case target && want.ID != "" && want != row.BlockedSource:
					row.Nodes[node.ID] = blacklistNodeState{State: "outdated"}
				case want.ID != "" && want != have:
					row.Nodes[node.ID] = pending
				case want.ID != "" || have.ID != "":
					row.Nodes[node.ID] = blacklistNodeState{State: "outdated"}
				case target:
					row.Nodes[node.ID] = blacklistNodeState{State: "draft"}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		hits, err := s.recentBlacklistHits()
		if err != nil {
			return nil, err
		}
		for i := range rows {
			rows[i].Hits24h = hits[rows[i].ID]
		}
	}
	return map[string]any{"rules": rows, "protectedHosts": protected, "machines": machines, "settings": settings}, nil
}

func validateBlacklistScope(tx *sql.Tx, rule *blacklistRule, protected []string) error {
	rule.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rule.Domain)), ".")
	if rule.Domain != "" || rule.SiteID != "" {
		if !domainOK(rule.Domain, true) || rule.SiteID == "" || len(rule.NodeIDs) != 0 {
			return problem(400, "请选择一个有效的服务和域名")
		}
		if slices.Contains(protected, rule.Domain) {
			return problem(400, "控制台域名 %s 不能加入黑名单作用范围", rule.Domain)
		}
		site, err := load[protocol.Site](tx, "site", rule.SiteID)
		if err != nil {
			return err
		}
		if !worker.BlacklistCovers(site.Domains, rule.Domain) {
			return problem(400, "域名 %s 未绑定到该服务", rule.Domain)
		}
	}
	slices.Sort(rule.NodeIDs)
	rule.NodeIDs = slices.Compact(rule.NodeIDs)
	for _, id := range rule.NodeIDs {
		if _, err := activeNode(tx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) saveBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		blacklistRule
		CIDRs          []string `json:"cidrs"`
		PublishNodeIDs []string `json:"publishNodeIds"`
		Publish        bool     `json:"publish"`
		ScopeNodeIDs   []string `json:"scopeNodeIds"`
		LifetimeHours  *int     `json:"lifetimeHours"`
		Source         string   `json:"source"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.PublishNodeIDs) != 0 {
		return nil, problem(400, "保存只更新草稿，请使用机器黑名单下发")
	}
	batch := input.CIDRs != nil
	if batch && (r.Method != http.MethodPost || input.CIDR != "" || len(input.CIDRs) == 0 || len(input.CIDRs) > 1024) {
		return nil, problem(400, "批量新增须填写 1–1024 个 IP 或 CIDR")
	}
	if input.Source != "log" && input.Source != "import" && input.Source != "manual" {
		input.Source = "manual"
	}
	if input.Source == "import" && !batch {
		return nil, problem(400, "导入需要填写规则列表")
	}
	if len(strings.TrimSpace(input.Note)) > 512 {
		return nil, problem(400, "备注最多 512 字节")
	}
	now := time.Now().UTC()
	if input.LifetimeHours != nil {
		if !validBlacklistLifetime(*input.LifetimeHours) {
			return nil, problem(400, "请选择有效的封禁时长")
		}
		input.ExpiresAt = blacklistExpiryAfter(now, *input.LifetimeHours)
	}
	if input.ExpiresAt != nil && !input.ExpiresAt.After(now) {
		return nil, problem(400, "封禁到期时间须晚于当前时间")
	}
	input.Expired = false
	input.Automatic = false
	input.PendingNodes = nil
	addresses := input.CIDRs
	if !batch {
		addresses = []string{input.CIDR}
	}
	protected := s.controlHosts(r)
	var publishTargets []string
	if input.Publish {
		publishTargets = input.NodeIDs
		input.NodeIDs = input.ScopeNodeIDs
	}
	saved := make([]blacklistRule, 0, len(addresses))
	revisions := map[string]int64{}
	machines := map[string]blacklistMachine{}
	skipped := []blacklistImportLine{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := validateBlacklistScope(tx, &input.blacklistRule, protected); err != nil {
			return err
		}
		updateID := r.PathValue("id")
		var previous blacklistRule
		if updateID != "" {
			var err error
			previous, err = load[blacklistRule](tx, blacklistKind, updateID)
			if err != nil {
				return err
			}
			if input.LifetimeHours == nil && input.ExpiresAt == nil {
				input.ExpiresAt = previous.ExpiresAt
			}
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for _, rule := range rules {
			if updateID != rule.ID && rule.SiteID == input.SiteID && rule.Domain == input.Domain && slices.Equal(rule.NodeIDs, input.NodeIDs) {
				seen[rule.CIDR] = true
			}
		}
		updatedAt := now.Format(time.RFC3339Nano)
		for index, address := range addresses {
			entry, err := worker.NormalizeAccessEntry(protocol.AccessEntry{CIDR: address, Note: input.Note})
			if err != nil {
				if input.Source == "import" {
					skipped = append(skipped, blacklistImportLine{Line: index + 1, Address: address, State: "invalid", Error: err.Error()})
					continue
				}
				return problem(400, "%s", err)
			}
			if seen[entry.CIDR] {
				if input.Source == "import" {
					skipped = append(skipped, blacklistImportLine{Line: index + 1, Address: address, CIDR: entry.CIDR, State: "duplicate"})
					continue
				}
				return problem(409, "%s 已存在于同一作用范围", entry.CIDR)
			}
			seen[entry.CIDR] = true
			rule := input.blacklistRule
			rule.ID = updateID
			if rule.ID == "" {
				rule.ID = id()
			}
			rule.CIDR, rule.Note, rule.UpdatedAt = entry.CIDR, entry.Note, updatedAt
			saved = append(saved, rule)
		}
		for _, rule := range saved {
			if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
				return err
			}
		}
		action := "created"
		if previous.ID != "" {
			action = "updated"
		} else if input.Source == "import" {
			action = "imported"
		}
		if err := s.recordBlacklistAudit(tx, action, input.Source, previous.Note, saved); err != nil {
			return err
		}
		if input.Publish && len(saved) > 0 {
			if len(publishTargets) == 0 {
				scope := saved
				if previous.ID != "" {
					scope = append(slices.Clone(saved), previous)
				}
				publishTargets, err = blacklistTargetIDs(tx, scope)
				if err != nil {
					return err
				}
			}
			rules = slices.DeleteFunc(rules, func(rule blacklistRule) bool { return rule.ID == updateID })
			return applyBlacklist(tx, append(rules, saved...), publishTargets, protected, revisions, machines, true)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	result := map[string]any{"revisions": revisions, "machines": machines}
	if batch {
		result["rules"] = saved
		result["skipped"] = skipped
	} else {
		result["rule"] = saved[0]
	}
	return result, nil
}

func blacklistTargetIDs(tx *sql.Tx, rules []blacklistRule) ([]string, error) {
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, node := range nodes {
		if node.RetiredAt != nil || node.DetachPending || node.LastSeen.IsZero() && node.DesiredRevision == 0 {
			continue
		}
		desired, applied, err := revisionsForNode(tx, node)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(rules, func(rule blacklistRule) bool {
			return blacklistTarget(node.ID, desired, rule) ||
				slices.ContainsFunc(applied.BlockedSources, func(source protocol.BlockedSource) bool { return source.ID == rule.ID })
		}) {
			ids = append(ids, node.ID)
		}
	}
	return ids, nil
}

func (s *Server) publishBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		RuleIDs []string `json:"ruleIds"`
		NodeIDs []string `json:"nodeIds"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.RuleIDs) != 0 {
		return nil, problem(400, "请选择机器，下发该机器的整份黑名单")
	}
	if len(input.NodeIDs) == 0 {
		return nil, problem(400, "请选择下发机器")
	}
	revisions := map[string]int64{}
	machines := map[string]blacklistMachine{}
	protected := s.controlHosts(r)
	err := transaction(s.db, func(tx *sql.Tx) error {
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		if err := applyBlacklist(tx, rules, input.NodeIDs, protected, revisions, machines, false); err != nil {
			return err
		}
		if len(revisions) == 0 {
			return nil
		}
		return s.recordBlacklistAudit(tx, "published", "manual", "", nil)
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"machines": machines, "revisions": revisions}, nil
}

func (s *Server) deleteBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.removeBlacklist(r, []string{r.PathValue("id")}, false)
}

type blacklistBatch struct {
	IDs     []string `json:"ids"`
	Publish bool     `json:"publish"`
}

func readBlacklistBatch(r *http.Request) (blacklistBatch, error) {
	var input blacklistBatch
	err := read(r, &input)
	if err == nil && (len(input.IDs) == 0 || len(input.IDs) > 1024) {
		err = problem(400, "请选择 1–1024 条规则")
	}
	slices.Sort(input.IDs)
	input.IDs = slices.Compact(input.IDs)
	return input, err
}

func (s *Server) batchDeleteBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	input, err := readBlacklistBatch(r)
	if err != nil {
		return nil, err
	}
	return s.removeBlacklist(r, input.IDs, input.Publish)
}

func (s *Server) removeBlacklist(r *http.Request, ids []string, publish bool) (any, error) {
	revisions := map[string]int64{}
	machines := map[string]blacklistMachine{}
	protected := s.controlHosts(r)
	err := transaction(s.db, func(tx *sql.Tx) error {
		removed := make([]blacklistRule, 0, len(ids))
		for _, id := range ids {
			rule, err := load[blacklistRule](tx, blacklistKind, id)
			if err != nil {
				return err
			}
			if rule.Automatic {
				rule.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			}
			if err := put(tx, blacklistRemovedKind, id, rule); err != nil {
				return err
			}
			if err := remove(tx, blacklistKind, id); err != nil {
				return err
			}
			removed = append(removed, rule)
		}
		if err := s.recordBlacklistAudit(tx, "removed", "manual", "", removed); err != nil {
			return err
		}
		if !publish {
			return nil
		}
		targets, err := blacklistTargetIDs(tx, removed)
		if err != nil {
			return err
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		return applyBlacklist(tx, rules, targets, protected, revisions, machines, true)
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"ok": true, "removed": len(ids), "revisions": revisions, "machines": machines}, nil
}

func (s *Server) restoreBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	input, err := readBlacklistBatch(r)
	if err != nil {
		return nil, err
	}
	protected := s.controlHosts(r)
	err = transaction(s.db, func(tx *sql.Tx) error {
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		restored := make([]blacklistRule, 0, len(input.IDs))
		for _, id := range input.IDs {
			rule, err := load[blacklistRule](tx, blacklistRemovedKind, id)
			archived := err == nil
			if errors.Is(err, sql.ErrNoRows) {
				rule, err = restoreSourceFromRevisions(tx, id)
			}
			if err != nil {
				return err
			}
			if rule.Expired || rule.ExpiresAt != nil && !rule.ExpiresAt.After(time.Now()) {
				return problem(409, "%s 已过期，请延长有效期后恢复", rule.CIDR)
			}
			if err := validateBlacklistScope(tx, &rule, protected); err != nil {
				return err
			}
			if slices.ContainsFunc(rules, func(other blacklistRule) bool {
				return other.CIDR == rule.CIDR && other.SiteID == rule.SiteID && other.Domain == rule.Domain && slices.Equal(other.NodeIDs, rule.NodeIDs)
			}) {
				return problem(409, "%s 已存在于同一作用范围", rule.CIDR)
			}
			rule.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if err := put(tx, blacklistKind, id, rule); err != nil {
				return err
			}
			if archived {
				if err := remove(tx, blacklistRemovedKind, id); err != nil {
					return err
				}
			}
			rules = append(rules, rule)
			restored = append(restored, rule)
		}
		return s.recordBlacklistAudit(tx, "restored", "manual", "", restored)
	})
	return map[string]any{"restored": len(input.IDs)}, err
}

func restoreSourceFromRevisions(tx *sql.Tx, id string) (blacklistRule, error) {
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return blacklistRule{}, err
	}
	var rule blacklistRule
	for _, node := range nodes {
		if node.RetiredAt != nil || node.DetachPending || node.DesiredRevision == 0 {
			continue
		}
		desired, applied, err := revisionsForNode(tx, node)
		if err != nil {
			return blacklistRule{}, err
		}
		source := blacklistReceipts(desired)[id]
		if source.ID == "" {
			source = blacklistReceipts(applied)[id]
		}
		if source.ID == "" {
			continue
		}
		if rule.ID != "" && rule.BlockedSource != source {
			return blacklistRule{}, problem(409, "各机器保留的规则内容不同，请重新添加")
		}
		rule.BlockedSource = source
		// Older releases dropped the rule metadata. Keep a global rule
		// limited to machines known to have received it.
		if source.Domain == "" {
			rule.NodeIDs = append(rule.NodeIDs, node.ID)
		}
	}
	if rule.ID == "" {
		return rule, sql.ErrNoRows
	}
	return rule, nil
}

// The desired snapshot is the base so a blacklist publish does not pull in
// service drafts. Only the entire blacklist projection for this Worker changes.
func prepareBlacklist(tx *sql.Tx, node Node, desired, applied protocol.Snapshot, rules []blacklistRule, protected []string) (blacklistMachine, protocol.Snapshot, error) {
	next := desired
	next.BlockedSources = nil
	now := time.Now()
	existing := blacklistReceipts(desired)
	for _, rule := range rules {
		if rule.Automatic && rule.ExpiresAt != nil && dynamicBansEnabled(node) && existing[rule.ID].ID == "" {
			continue
		}
		if (rule.ExpiresAt == nil || rule.ExpiresAt.After(now)) && blacklistTarget(node.ID, desired, rule) {
			next.BlockedSources = append(next.BlockedSources, rule.BlockedSource)
		}
	}
	slices.SortFunc(next.BlockedSources, func(a, b protocol.BlockedSource) int { return strings.Compare(a.ID, b.ID) })
	next.BlacklistExemptHosts = nil
	if len(next.BlockedSources) != 0 {
		exempt := slices.Concat(desired.BlacklistExemptHosts, protected)
		slices.Sort(exempt)
		next.BlacklistExemptHosts = slices.Compact(exempt)
	}
	machine := blacklistMachine{DesiredRevision: node.DesiredRevision, AppliedRevision: node.AppliedRevision,
		DraftCount: len(next.BlockedSources), AppliedCount: len(applied.BlockedSources)}
	planned, serving := blacklistReceipts(next), blacklistReceipts(applied)
	for id, rule := range planned {
		if current, ok := serving[id]; !ok {
			machine.Added++
		} else if current != rule {
			machine.Changed++
		}
	}
	for id := range serving {
		if _, ok := planned[id]; !ok {
			machine.Removed++
		}
	}
	waiting := !sameBlacklist(desired, applied)
	failed := waiting && node.AttemptedRevision == node.DesiredRevision && node.ApplyError != ""
	if failed {
		machine.Error = node.ApplyError
	}
	switch {
	case !sameBlacklist(next, desired):
		machine.State = "draft"
	case failed:
		machine.State = "failed"
	case waiting:
		machine.State = "queued"
	case len(next.BlockedSources) != 0:
		machine.State = "applied"
	default:
		machine.State = "unchanged"
	}
	if machine.State != "draft" && machine.State != "failed" && machine.State != "queued" {
		return machine, next, nil
	}
	if node.DesiredRevision == 0 {
		next.LogPolicy = defaultLogPolicy()
	}
	var err error
	switch {
	case node.recovering():
		err = problem(409, "机器正在恢复对账，请先核对恢复配置")
	case machine.State == "draft" || machine.State == "failed":
		err = guardMigration(tx, node.ID)
	}
	if err == nil {
		err = checkCapabilities(node, next)
	}
	var userError *apiError
	if errors.As(err, &userError) {
		machine.State, machine.BlockedReason = "blocked", userError.message
		return machine, next, nil
	}
	return machine, next, err
}

func sameBlacklist(a, b protocol.Snapshot) bool {
	return slices.Equal(a.BlockedSources, b.BlockedSources) && slices.Equal(a.BlacklistExemptHosts, b.BlacklistExemptHosts)
}

func applyBlacklist(tx *sql.Tx, rules []blacklistRule, nodeIDs, protected []string, revisions map[string]int64, machines map[string]blacklistMachine, allowBlocked bool) error {
	type change struct {
		node     Node
		snapshot protocol.Snapshot
	}
	var changes []change
	for _, id := range nodeIDs {
		if _, seen := machines[id]; seen {
			continue
		}
		node, err := activeNode(tx, id)
		if err != nil {
			return err
		}
		if node.LastSeen.IsZero() && node.DesiredRevision == 0 {
			return problem(409, "机器 %s 尚未接入", node.Name)
		}
		desired, applied, err := revisionsForNode(tx, node)
		if err != nil {
			return err
		}
		machine, snap, err := prepareBlacklist(tx, node, desired, applied, rules, protected)
		if err != nil {
			return err
		}
		machines[id] = machine
		if machine.State == "blocked" {
			if allowBlocked {
				continue
			}
			return problem(409, "%s：%s", node.Name, machine.BlockedReason)
		}
		if machine.State != "draft" && machine.State != "failed" {
			continue
		}
		if _, err := validateRendered(snap); err != nil {
			return err
		}
		changes = append(changes, change{node, snap})
	}
	for _, change := range changes {
		if err := saveRevision(tx, &change.node, change.snapshot); err != nil {
			return err
		}
		id := change.node.ID
		revisions[id] = change.node.DesiredRevision
		machine := machines[id]
		machine.State, machine.Error, machine.DesiredRevision = "queued", "", change.node.DesiredRevision
		machines[id] = machine
	}
	return nil
}
