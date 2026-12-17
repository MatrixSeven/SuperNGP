package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

const blacklistAuditKind = "blacklist-audit"
const blacklistExpiryKind = "blacklist-expiry"

type blacklistSettings struct {
	DefaultHours int `json:"defaultHours"`
}

func validBlacklistLifetime(hours int) bool {
	return hours == 0 || hours == 1 || hours == 24 || hours == 168 || hours == 720
}

func blacklistExpiryAfter(start time.Time, hours int) *time.Time {
	if hours == 0 {
		return nil
	}
	expiry := start.Add(time.Duration(hours) * time.Hour).UTC()
	return &expiry
}

func loadBlacklistSettings(db queryer) (blacklistSettings, error) {
	settings, err := load[blacklistSettings](db, "system", "blacklist")
	if errors.Is(err, sql.ErrNoRows) {
		return blacklistSettings{DefaultHours: 24}, nil
	}
	return settings, err
}

func (s *Server) saveBlacklistSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	var settings blacklistSettings
	if err := read(r, &settings); err != nil {
		return nil, err
	}
	if !validBlacklistLifetime(settings.DefaultHours) {
		return nil, problem(400, "请选择有效的封禁时长")
	}
	return settings, put(s.db, "system", "blacklist", settings)
}

type blacklistAudit struct {
	ID         string          `json:"id"`
	Time       time.Time       `json:"time"`
	Actor      string          `json:"actor"`
	Action     string          `json:"action"`
	Source     string          `json:"source"`
	BeforeNote string          `json:"beforeNote,omitempty"`
	Rules      []blacklistRule `json:"rules,omitempty"`
}

func (s *Server) recordBlacklistAudit(tx *sql.Tx, action, source, beforeNote string, rules []blacklistRule) error {
	if action != "published" && len(rules) == 0 {
		return nil
	}
	row := blacklistAudit{ID: id(), Time: time.Now().UTC(), Actor: "系统", Action: action, Source: source, BeforeNote: beforeNote, Rules: rules}
	if source != "system" {
		admin, err := load[administrator](tx, "system", "admin")
		if err != nil {
			return err
		}
		row.Actor = admin.Username
	}
	if len(rules) > 0 {
		if err := put(tx, "system", "ban-tag", row.ID); err != nil {
			return err
		}
	}
	return put(tx, blacklistAuditKind, row.ID, row)
}

func (s *Server) listBlacklistAudit(_ http.ResponseWriter, r *http.Request) (any, error) {
	query := "SELECT body FROM objects WHERE kind=?"
	args := []any{blacklistAuditKind}
	if before := r.URL.Query().Get("before"); before != "" {
		query += " AND rowid < (SELECT rowid FROM objects WHERE kind=? AND id=?)"
		args = append(args, blacklistAuditKind, before)
	}
	rows, err := s.db.QueryContext(r.Context(), query+" ORDER BY rowid DESC LIMIT 101", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []blacklistAudit{}
	for rows.Next() {
		var raw []byte
		var row blacklistAudit
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	next := ""
	if len(result) > 100 {
		result = result[:100]
		next = result[len(result)-1].ID
	}
	return map[string]any{"rows": result, "next": next}, rows.Err()
}

type blacklistImportLine struct {
	Line    int    `json:"line"`
	Address string `json:"address"`
	CIDR    string `json:"cidr,omitempty"`
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) previewBlacklistImport(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		blacklistRule
		CIDRs []string `json:"cidrs"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.CIDRs) == 0 || len(input.CIDRs) > 1024 {
		return nil, problem(400, "请选择 1–1024 条导入记录")
	}
	rows := make([]blacklistImportLine, 0, len(input.CIDRs))
	protected := s.controlHosts(r)
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := validateBlacklistScope(tx, &input.blacklistRule, protected); err != nil {
			return err
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for _, rule := range rules {
			if rule.SiteID == input.SiteID && rule.Domain == input.Domain && slices.Equal(rule.NodeIDs, input.NodeIDs) {
				seen[rule.CIDR] = true
			}
		}
		for index, address := range input.CIDRs {
			line := blacklistImportLine{Line: index + 1, Address: address}
			entry, err := worker.NormalizeAccessEntry(protocol.AccessEntry{CIDR: address})
			line.CIDR = entry.CIDR
			switch {
			case err != nil:
				line.State, line.Error = "invalid", err.Error()
			case seen[entry.CIDR]:
				line.State = "duplicate"
			default:
				line.State = "valid"
				seen[entry.CIDR] = true
			}
			rows = append(rows, line)
		}
		return nil
	})
	return rows, err
}

func (s *Server) extendBlacklist(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		blacklistBatch
		Hours int `json:"hours"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1024 || !validBlacklistLifetime(input.Hours) {
		return nil, problem(400, "请选择 1–1024 条规则和有效的封禁时长")
	}
	protected := s.controlHosts(r)
	revisions := map[string]int64{}
	machines := map[string]blacklistMachine{}
	now := time.Now().UTC()
	err := transaction(s.db, func(tx *sql.Tx) error {
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		updated := make([]blacklistRule, 0, len(input.IDs))
		slices.Sort(input.IDs)
		for _, id := range slices.Compact(input.IDs) {
			rule, err := load[blacklistRule](tx, blacklistKind, id)
			if errors.Is(err, sql.ErrNoRows) {
				rule, err = load[blacklistRule](tx, blacklistRemovedKind, id)
				if err == nil && !rule.Expired {
					return problem(409, "%s 待撤销，请先恢复到草稿", rule.CIDR)
				}
				if err == nil {
					if slices.ContainsFunc(rules, func(other blacklistRule) bool {
						return other.CIDR == rule.CIDR && other.Domain == rule.Domain && other.SiteID == rule.SiteID && slices.Equal(other.NodeIDs, rule.NodeIDs)
					}) {
						return problem(409, "%s 已存在于同一作用范围", rule.CIDR)
					}
					if err := remove(tx, blacklistRemovedKind, id); err != nil {
						return err
					}
					if err := remove(tx, blacklistExpiryKind, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
				}
			}
			if err != nil {
				return err
			}
			if err := validateBlacklistScope(tx, &rule, protected); err != nil {
				return err
			}
			if rule.ExpiresAt == nil && input.Hours != 0 {
				return problem(409, "%s 已永久封禁", rule.CIDR)
			}
			start := now
			if rule.ExpiresAt != nil && rule.ExpiresAt.After(start) {
				start = *rule.ExpiresAt
			}
			if input.Hours == 0 {
				rule.Automatic = false
			}
			rule.ExpiresAt, rule.Expired, rule.UpdatedAt = blacklistExpiryAfter(start, input.Hours), false, now.Format(time.RFC3339Nano)
			if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
				return err
			}
			rules = slices.DeleteFunc(rules, func(current blacklistRule) bool { return current.ID == rule.ID })
			rules = append(rules, rule)
			updated = append(updated, rule)
		}
		if err := s.recordBlacklistAudit(tx, "extended", "manual", "", updated); err != nil {
			return err
		}
		if input.Publish {
			ids, err := blacklistTargetIDs(tx, updated)
			if err != nil {
				return err
			}
			return applyBlacklist(tx, rules, ids, protected, revisions, machines, true)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"revisions": revisions, "machines": machines}, nil
}

func (s *Server) changeBlacklistScope(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		blacklistBatch
		blacklistRule
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1024 {
		return nil, problem(400, "请选择 1–1024 条规则")
	}
	protected := s.controlHosts(r)
	revisions := map[string]int64{}
	machines := map[string]blacklistMachine{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := validateBlacklistScope(tx, &input.blacklistRule, protected); err != nil {
			return err
		}
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		selected := make(map[string]bool, len(input.IDs))
		for _, id := range input.IDs {
			selected[id] = true
		}
		seen := make(map[string]bool)
		for _, rule := range rules {
			if !selected[rule.ID] && rule.Domain == input.Domain && rule.SiteID == input.SiteID && slices.Equal(rule.NodeIDs, input.NodeIDs) {
				seen[rule.CIDR] = true
			}
		}
		updated, original := []blacklistRule{}, []blacklistRule{}
		for i, rule := range rules {
			if !selected[rule.ID] {
				continue
			}
			if seen[rule.CIDR] {
				return problem(409, "%s 已存在于同一作用范围", rule.CIDR)
			}
			seen[rule.CIDR] = true
			original = append(original, rule)
			rule.SiteID, rule.Domain, rule.NodeIDs = input.SiteID, input.Domain, input.NodeIDs
			rule.Automatic, rule.PendingNodes = false, nil
			rule.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
				return err
			}
			rules[i] = rule
			updated = append(updated, rule)
		}
		if len(updated) != len(selected) {
			return problem(409, "部分规则已移除或过期，请刷新")
		}
		if err := s.recordBlacklistAudit(tx, "scope", "manual", "", updated); err != nil {
			return err
		}
		if input.Publish {
			targets, err := blacklistTargetIDs(tx, append(original, updated...))
			if err != nil {
				return err
			}
			return applyBlacklist(tx, rules, targets, protected, revisions, machines, true)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"revisions": revisions, "machines": machines}, nil
}

func (s *Server) expireBlacklist(now time.Time) error {
	_, err := s.updateTemporaryBans(now, "")
	return err
}

func (s *Server) updateTemporaryBans(now time.Time, releaseID string) (map[string]int64, error) {
	revisions := map[string]int64{}
	var dynamicNodes []string
	err := transaction(s.db, func(tx *sql.Tx) error {
		rules, err := list[blacklistRule](tx, blacklistKind)
		if err != nil {
			return err
		}
		pending, err := list[string](tx, blacklistExpiryKind)
		if err != nil {
			return err
		}
		expired := []blacklistRule{}
		for _, rule := range rules {
			if releaseID != "" {
				if rule.ID != releaseID || !rule.Automatic {
					continue
				}
				rule.ExpiresAt = &now
			} else if rule.ExpiresAt == nil || rule.ExpiresAt.After(now) {
				continue
			}
			rule.Expired, rule.UpdatedAt = true, now.UTC().Format(time.RFC3339Nano)
			rule.PendingNodes = nil
			if err := put(tx, blacklistRemovedKind, rule.ID, rule); err != nil {
				return err
			}
			if err := remove(tx, blacklistKind, rule.ID); err != nil {
				return err
			}
			if err := put(tx, blacklistExpiryKind, rule.ID, rule.ID); err != nil {
				return err
			}
			expired = append(expired, rule)
			pending = append(pending, rule.ID)
		}
		var additions []blacklistRule
		var protected []string
		action, source := "expired", "system"
		if releaseID != "" {
			if len(expired) == 0 {
				return problem(409, "该自动封禁已解除或不存在")
			}
			action, source = "released", "manual"
		} else {
			additions, protected, err = s.newAutoBans(tx, rules, now)
			if err != nil {
				return err
			}
		}
		if len(pending) == 0 && len(additions) == 0 {
			return nil
		}
		if err := s.recordBlacklistAudit(tx, action, source, "", expired); err != nil {
			return err
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		expiryIDs, retry := make(map[string]bool, len(pending)), make(map[string]bool)
		deferred := make(map[string][]string)
		for _, id := range pending {
			expiryIDs[id] = true
		}
		for _, node := range nodes {
			if node.RetiredAt != nil || node.DetachPending || node.DesiredRevision == 0 {
				continue
			}
			snap, err := revision(tx, node.ID, node.DesiredRevision)
			if err != nil {
				return err
			}
			dynamic := dynamicBansEnabled(node)
			if dynamic {
				dynamicNodes = append(dynamicNodes, node.ID)
			}
			var removed []string
			// Only alter the named rules in the desired snapshot. Publishing
			// the full blacklist here would also deploy unrelated drafts.
			snap.BlockedSources = slices.DeleteFunc(snap.BlockedSources, func(rule protocol.BlockedSource) bool {
				if !expiryIDs[rule.ID] {
					return false
				}
				removed = append(removed, rule.ID)
				return true
			})
			before := len(snap.BlockedSources)
			for _, rule := range additions {
				if dynamic || len(rule.PendingNodes) > 0 && !slices.Contains(rule.PendingNodes, node.ID) ||
					!blacklistTarget(node.ID, snap, rule) ||
					slices.ContainsFunc(snap.BlockedSources, func(b protocol.BlockedSource) bool { return b.ID == rule.ID }) {
					continue
				}
				if !slices.Contains(node.Capabilities, protocol.IPBlacklistCapability) {
					deferred[rule.ID] = append(deferred[rule.ID], node.ID)
					continue
				}
				snap.BlockedSources = append(snap.BlockedSources, rule.BlockedSource)
			}
			if len(snap.BlockedSources) > before {
				exempt := slices.Concat(snap.BlacklistExemptHosts, protected)
				slices.Sort(exempt)
				snap.BlacklistExemptHosts = slices.Compact(exempt)
			} else if len(removed) == 0 {
				continue
			}
			if len(snap.BlockedSources) == 0 {
				snap.BlacklistExemptHosts = nil
			}
			if node.recovering() {
				err = problem(409, "机器正在恢复对账")
			} else {
				err = guardMigration(tx, node.ID)
			}
			if err != nil {
				var known *apiError
				if !errors.As(err, &known) {
					return err
				}
				for _, id := range removed {
					retry[id] = true
				}
				for _, addition := range snap.BlockedSources[before:] {
					deferred[addition.ID] = append(deferred[addition.ID], node.ID)
				}
				continue
			}
			slices.SortFunc(snap.BlockedSources, func(a, b protocol.BlockedSource) int { return strings.Compare(a.ID, b.ID) })
			if _, err := validateRendered(snap); err != nil {
				return err
			}
			if err := saveRevision(tx, &node, snap); err != nil {
				return err
			}
			revisions[node.ID] = node.DesiredRevision
		}
		for _, rule := range additions {
			if !slices.Equal(rule.PendingNodes, deferred[rule.ID]) {
				rule.PendingNodes = deferred[rule.ID]
				if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
					return err
				}
			}
		}
		for _, id := range pending {
			if !retry[id] {
				if err := remove(tx, blacklistExpiryKind, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	s.wake(dynamicNodes...)
	return revisions, nil
}
