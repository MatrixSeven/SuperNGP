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

type blacklistRule struct {
	protocol.BlockedSource
	Note      string   `json:"note,omitempty"`
	NodeIDs   []string `json:"nodeIds,omitempty"`
	UpdatedAt string   `json:"updatedAt"`
}

type blacklistNodeState struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type blacklistRow struct {
	blacklistRule
	Nodes   map[string]blacklistNodeState `json:"nodes"`
	Deleted bool                          `json:"deleted,omitempty"`
}

func (s *Server) blacklistRoutes() {
	s.conditionalRoute("GET /api/blacklist", s.listBlacklist)
	s.route("POST /api/blacklist", true, s.saveBlacklist)
	s.route("PUT /api/blacklist/{id}", true, s.saveBlacklist)
	s.route("DELETE /api/blacklist/{id}", true, s.deleteBlacklist)
	s.route("POST /api/blacklist/publish", true, s.publishBlacklist)
}

func (s *Server) controlHosts(r *http.Request) []string {
	var result []string
	for _, origin := range []string{s.opts.PublicURL, "http://" + r.Host} {
		u, err := url.Parse(origin)
		if err == nil {
			host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			if domainOK(host, false) && !slices.Contains(result, host) {
				result = append(result, host)
			}
		}
	}
	return result
}

func hasBlacklistDomain(snap protocol.Snapshot, rule blacklistRule) bool {
	return slices.ContainsFunc(snap.Sites, func(site protocol.Site) bool {
		return site.Enabled && site.ID == rule.SiteID && worker.BlacklistCovers(site.Domains, rule.Domain)
	})
}

func blacklistTarget(node string, snap protocol.Snapshot, rule blacklistRule) bool {
	if rule.SiteID == "" {
		return len(rule.NodeIDs) == 0 || slices.Contains(rule.NodeIDs, node)
	}
	return hasBlacklistDomain(snap, rule)
}

func blockedSource(snap protocol.Snapshot, id string) protocol.BlockedSource {
	for _, rule := range snap.BlockedSources {
		if rule.ID == id {
			return rule
		}
	}
	return protocol.BlockedSource{}
}

func (s *Server) listBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	rows := []blacklistRow{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		known := make(map[string]int)
		for _, rule := range rules {
			known[rule.ID] = len(rows)
			rows = append(rows, blacklistRow{blacklistRule: rule, Nodes: make(map[string]blacklistNodeState)})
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
			// Out-of-sync Workers can still serve a deleted rule until the
			// revocation is acknowledged. Keep it visible with its receipt.
			for _, rule := range applied.BlockedSources {
				if _, exists := known[rule.ID]; !exists {
					known[rule.ID] = len(rows)
					rows = append(rows, blacklistRow{blacklistRule: blacklistRule{BlockedSource: rule}, Nodes: make(map[string]blacklistNodeState), Deleted: true})
				}
			}
			pending := blacklistNodeState{State: "queued"}
			if node.DesiredRevision != 0 && node.AttemptedRevision == node.DesiredRevision && node.ApplyError != "" {
				pending = blacklistNodeState{State: "failed", Error: node.ApplyError}
			}
			for i := range rows {
				row := &rows[i]
				want := blockedSource(desired, row.ID)
				have := blockedSource(applied, row.ID)
				target := !row.Deleted && blacklistTarget(node.ID, desired, row.blacklistRule)
				switch {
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
	return map[string]any{"rules": rows, "protectedHosts": s.controlHosts(r)}, err
}

func validateBlacklistRule(tx *sql.Tx, rule *blacklistRule, protected []string) error {
	entry, err := worker.NormalizeAccessEntry(protocol.AccessEntry{CIDR: rule.CIDR, Note: rule.Note})
	if err != nil {
		return problem(400, "%s", err)
	}
	rule.CIDR, rule.Note = entry.CIDR, entry.Note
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
		PublishNodeIDs []string `json:"publishNodeIds"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	protected := s.controlHosts(r)
	revisions := map[string]int64{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := validateBlacklistRule(tx, &input.blacklistRule, protected); err != nil {
			return err
		}
		id, err := objectID(tx, r, blacklistKind)
		if err != nil {
			return err
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		for _, rule := range rules {
			if id != rule.ID && rule.CIDR == input.CIDR && rule.SiteID == input.SiteID && rule.Domain == input.Domain && slices.Equal(rule.NodeIDs, input.NodeIDs) {
				return problem(409, "该 IP 或网段已存在于同一作用范围")
			}
		}
		input.ID, input.UpdatedAt = id, time.Now().UTC().Format(time.RFC3339Nano)
		if err := put(tx, blacklistKind, id, input.blacklistRule); err != nil {
			return err
		}
		if len(input.PublishNodeIDs) == 0 {
			return nil
		}
		return applyBlacklist(tx, map[string]*blacklistRule{id: &input.blacklistRule}, input.PublishNodeIDs, protected, revisions)
	})
	return s.blacklistResult(input.blacklistRule, revisions, err)
}

func (s *Server) publishBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		RuleIDs []string `json:"ruleIds"`
		NodeIDs []string `json:"nodeIds"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.RuleIDs) == 0 || len(input.NodeIDs) == 0 {
		return nil, problem(400, "请选择规则和下发机器")
	}
	revisions := map[string]int64{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		rules := make(map[string]*blacklistRule)
		for _, id := range input.RuleIDs {
			rule, err := load[blacklistRule](tx, blacklistKind, id)
			if errors.Is(err, sql.ErrNoRows) {
				// A deleted rule can be selected again to retry its revocation.
				rules[id] = nil
				continue
			}
			if err != nil {
				return err
			}
			rules[id] = &rule
		}
		return applyBlacklist(tx, rules, input.NodeIDs, s.controlHosts(r), revisions)
	})
	return s.blacklistResult(blacklistRule{}, revisions, err)
}

func (s *Server) deleteBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	revisions := map[string]int64{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := remove(tx, blacklistKind, id); err != nil {
			return err
		}
		return applyBlacklist(tx, map[string]*blacklistRule{id: nil}, nil, s.controlHosts(r), revisions)
	})
	return s.blacklistResult(blacklistRule{}, revisions, err)
}

func (s *Server) blacklistResult(rule blacklistRule, revisions map[string]int64, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"rule": rule, "revisions": revisions}, nil
}

// Use the last queued snapshots as the base, and update only the selected
// blacklist IDs. Current service drafts, certificates and HTTP-01 stay intact.
func applyBlacklist(tx *sql.Tx, rules map[string]*blacklistRule, nodeIDs, protected []string, revisions map[string]int64) error {
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return err
	}
	var updated []string
	for _, node := range nodes {
		if node.RetiredAt != nil || node.DetachPending || node.LastSeen.IsZero() && node.DesiredRevision == 0 {
			continue
		}
		if len(nodeIDs) != 0 && !slices.Contains(nodeIDs, node.ID) {
			continue
		}
		snap, applied, err := revisionsForNode(tx, node)
		if err != nil {
			return err
		}
		var next []protocol.BlockedSource
		matched := false
		for _, rule := range snap.BlockedSources {
			if _, replace := rules[rule.ID]; replace {
				matched = true
			} else {
				next = append(next, rule)
			}
		}
		for id, rule := range rules {
			if rule != nil && blacklistTarget(node.ID, snap, *rule) {
				next = append(next, rule.BlockedSource)
				matched = true
			} else if blockedSource(applied, id).ID != "" {
				matched = true
			}
		}
		if !matched {
			continue
		}
		updated = append(updated, node.ID)
		slices.SortFunc(next, func(a, b protocol.BlockedSource) int { return strings.Compare(a.ID, b.ID) })
		exempt := slices.Concat(snap.BlacklistExemptHosts, protected)
		slices.Sort(exempt)
		exempt = slices.Compact(exempt)
		if len(next) == 0 {
			exempt = nil
		}
		failed := node.AttemptedRevision == node.DesiredRevision && node.ApplyError != ""
		if !failed && slices.Equal(next, snap.BlockedSources) && slices.Equal(exempt, snap.BlacklistExemptHosts) {
			revisions[node.ID] = node.DesiredRevision
			continue
		}
		if err := guardMigration(tx, node.ID); err != nil {
			return err
		}
		if node.DesiredRevision == 0 {
			snap, err = resolveSnapshot(tx, node.ID, func(protocol.Site) bool { return false })
			if err != nil {
				return err
			}
		}
		snap.BlockedSources, snap.BlacklistExemptHosts = next, exempt
		if err := checkCapabilities(node, snap); err != nil {
			return err
		}
		if _, err := validateRendered(snap); err != nil {
			return err
		}
		if err := saveRevision(tx, &node, snap); err != nil {
			return err
		}
		revisions[node.ID] = node.DesiredRevision
	}
	for _, id := range nodeIDs {
		if !slices.Contains(updated, id) {
			return problem(409, "机器 %s 不在所选黑名单规则的下发范围内，或其域名尚未发布", id)
		}
	}
	return nil
}
