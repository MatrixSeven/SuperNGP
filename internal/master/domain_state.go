package master

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

func changeDomainState(site *protocol.Site, domain string, enabled bool) bool {
	index := slices.Index(site.DisabledDomains, domain)
	switch {
	case index >= 0 && enabled:
		site.DisabledDomains = slices.Delete(site.DisabledDomains, index, index+1)
	case index < 0 && !enabled:
		site.DisabledDomains = append(site.DisabledDomains, domain)
		slices.Sort(site.DisabledDomains)
	default:
		return false
	}
	return true
}

func (s *Server) setDomainState(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		Domain  string `json:"domain"`
		Enabled *bool  `json:"enabled"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	domain := strings.ToLower(strings.TrimSpace(input.Domain))
	if input.Enabled == nil || !domainOK(domain, true) {
		return nil, problem(400, "请填写域名和入口开启状态")
	}

	revisions := make(map[string]int64)
	err := transaction(s.db, func(tx *sql.Tx) error {
		site, err := load[protocol.Site](tx, "site", r.PathValue("id"))
		if err != nil {
			return err
		}
		if !slices.Contains(site.Domains, domain) {
			return problem(404, "该域名不在此服务中")
		}
		if *input.Enabled && !site.Enabled {
			return problem(409, "请先启用所属服务")
		}
		locks, err := siteLocks(tx, site.ID)
		if err != nil {
			return err
		}
		if len(locks) > 0 {
			return problem(409, "%s", strings.Join(locks, "，"))
		}
		if changeDomainState(&site, domain, *input.Enabled) {
			if err := put(tx, "site", site.ID, site); err != nil {
				return err
			}
		}
		return updatePublishedDomainState(tx, site.ID, domain, *input.Enabled, revisions)
	})
	if err != nil {
		return nil, err
	}
	for id := range revisions {
		s.wake(id)
	}
	return map[string]any{"enabled": *input.Enabled, "revisions": revisions}, nil
}

// Modify the domain state in the last published site. Other draft edits and
// domain assignments are promoted only by the normal publish flow.
func updatePublishedDomainState(tx *sql.Tx, siteID, domain string, enabled bool, revisions map[string]int64) error {
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.RetiredAt != nil || node.DetachPending || node.DesiredRevision == 0 {
			continue
		}
		snap, err := revision(tx, node.ID, node.DesiredRevision)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(snap.Sites, func(site protocol.Site) bool {
			return site.ID == siteID && site.Enabled && slices.Contains(site.Domains, domain)
		})
		if index < 0 {
			continue
		}
		changed := changeDomainState(&snap.Sites[index], domain, enabled)
		if !changed && (node.AttemptedRevision != node.DesiredRevision || node.ApplyError == "") {
			continue
		}
		if err := guardMigration(tx, node.ID); err != nil {
			return err
		}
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
	return nil
}
