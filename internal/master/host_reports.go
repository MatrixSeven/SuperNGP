package master

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

func (s *Server) hostReports(window time.Duration) ([]protocol.HostMetrics, error) {
	sites, err := list[protocol.Site](s.db, "site")
	if err != nil {
		return nil, err
	}
	configured := make(map[string]map[string]bool, len(sites))
	for _, site := range sites {
		names := make(map[string]bool, len(site.Domains))
		for _, domain := range site.Domains {
			names[strings.ToLower(domain)] = true
		}
		configured[site.ID] = names
	}
	rows, err := s.db.Query("SELECT body FROM samples WHERE time>=?", time.Now().Add(-window).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	totals := make(map[protocol.HostKey]protocol.HostMetrics)
	for rows.Next() {
		var raw []byte
		var sample struct {
			Hosts []protocol.HostMetrics `json:"hosts"`
		}
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &sample); err != nil {
			return nil, err
		}
		for _, observed := range sample.Hosts {
			host := protocol.ConfiguredHost(configured[observed.SiteID], observed.Host)
			if host == "" {
				continue
			}
			key := protocol.HostKey{SiteID: observed.SiteID, Host: host}
			sum := totals[key]
			sum.SiteID, sum.Host = key.SiteID, key.Host
			sum.Add(observed)
			totals[key] = sum
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]protocol.HostMetrics, 0, len(totals))
	for _, metrics := range totals {
		out = append(out, metrics)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SiteID != out[j].SiteID {
			return out[i].SiteID < out[j].SiteID
		}
		return out[i].Host < out[j].Host
	})
	return out, nil
}
