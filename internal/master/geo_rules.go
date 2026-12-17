package master

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

// A scoped rule owns one network list. It is resolved at publication time,
// never written into a service draft or offered as a manual deny list.
type geoPolicy struct {
	Scope        string `json:"scope"`
	Target       string `json:"target,omitempty"`
	Mode         string `json:"mode"`
	BlockUnknown bool   `json:"blockUnknown"`
	Drop         bool   `json:"drop"`
	ControlHost  string `json:"controlHost,omitempty"`
}

func geoRules(db queryer) ([]networkList, error) {
	return queryJSON[networkList](db, "SELECT body FROM objects WHERE kind=? AND id GLOB 'region_*' ORDER BY rowid", networkKind)
}

func (s *Server) listGeoRules(_ http.ResponseWriter, r *http.Request) (any, error) {
	rules, err := geoRules(s.db)
	s.geoIP.mu.RLock()
	ready := s.geoIP.reader != nil
	s.geoIP.mu.RUnlock()
	return map[string]any{"rules": rules, "ready": ready, "protectedHosts": s.controlHosts(r)}, err
}

func (s *Server) saveGeoRule(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !s.networkMu.TryLock() {
		return nil, problem(409, "正在处理另一份 IP 数据集")
	}
	defer s.networkMu.Unlock()
	var input struct {
		Regions []string  `json:"regions"`
		Policy  geoPolicy `json:"policy"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	p := input.Policy
	if len(input.Regions) == 0 || len(input.Regions) > 256 || (p.Mode != "allow" && p.Mode != "deny") {
		return nil, problem(400, "请选择访问模式和国家或地区")
	}
	p.ControlHost = ""
	if hosts := s.controlHosts(r); len(hosts) > 0 {
		p.ControlHost = hosts[0]
	}
	switch p.Scope {
	case "global":
		if p.Target != "" {
			return nil, problem(400, "全局规则不指定目标")
		}
	case "node":
		if _, err := mappingNode(s.db, p.Target); err != nil {
			return nil, err
		}
	case "site":
		site, err := load[protocol.Site](s.db, "site", p.Target)
		if err != nil {
			return nil, err
		}
		if worker.BlacklistCovers(site.Domains, p.ControlHost) {
			return nil, problem(400, "控制台所在服务不参与地区拦截")
		}
	default:
		return nil, problem(400, "请选择全局、机器或服务")
	}
	for i, v := range input.Regions {
		code, sub, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(v)), "/")
		if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' || ok && (sub == "" || len(sub) > 100) {
			return nil, problem(400, "无效的国家或地区")
		}
		input.Regions[i] = strings.TrimSpace(v)
	}
	slices.Sort(input.Regions)
	rules, err := geoRules(s.db)
	if err != nil {
		return nil, err
	}
	key := r.PathValue("id")
	found := false
	for _, rule := range rules {
		if rule.ID == key {
			found = true
			continue
		}
		if rule.Policy.Scope == p.Scope && rule.Policy.Target == p.Target {
			return nil, problem(409, "该范围已有地区规则，请编辑现有规则")
		}
	}
	if key == "" {
		key = "region_" + id()
	} else if !found {
		return nil, problem(404, "地区规则不存在")
	}
	// Manual changes stay drafts. Only MMDB refreshes update live digests.
	item := networkList{ID: key, Policy: &p, Regions: slices.Compact(input.Regions)}
	err = s.refreshNetworks(r.Context(), &item)
	return item, err
}

func applyGeoRule(site *protocol.Site, node string, rules []networkList) {
	var selected *networkList
	for i := range rules {
		p := rules[i].Policy
		switch p.Scope {
		case "site":
			if p.Target != site.ID {
				continue
			}
		case "node":
			if p.Target != node || selected != nil && selected.Policy.Scope == "site" {
				continue
			}
		case "global":
			if selected != nil {
				continue
			}
		}
		selected = &rules[i]
	}
	if selected == nil || worker.BlacklistCovers(site.Domains, selected.Policy.ControlHost) {
		return
	}
	if site.Protection == nil {
		site.Protection = &protocol.Protection{}
	}
	site.Protection.Lists = append(site.Protection.Lists, protocol.NetworkRef{ID: selected.ID, Digest: selected.Digest, Drop: selected.Policy.Drop})
}

func (s *Server) deleteGeoRule(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !s.networkMu.TryLock() {
		return nil, problem(409, "IP 数据集正在更新")
	}
	defer s.networkMu.Unlock()
	key := r.PathValue("id")
	if !strings.HasPrefix(key, "region_") {
		return nil, problem(404, "地区规则不存在")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		if err := remove(tx, networkKind, key); err != nil {
			return err
		}
		return pruneNetworks(tx, "")
	})
	return map[string]bool{"removed": err == nil}, err
}
