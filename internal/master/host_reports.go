package master

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type hostReport struct {
	protocol.HostMetrics
	reportCoverage
}

func (s *Server) hostReports(ctx context.Context, requested, window time.Duration, now time.Time) ([]hostReport, error) {
	sites, err := list[protocol.Site](s.db, "site")
	if err != nil {
		return nil, err
	}
	sources := map[string]map[string]bool{}
	configured := make(map[string]map[string]bool, len(sites))
	for _, site := range sites {
		sources[site.ID] = map[string]bool{}
		for _, id := range site.NodeIDs {
			sources[site.ID][id] = true
		}
		names := make(map[string]bool, len(site.Domains))
		for _, domain := range site.Domains {
			names[strings.ToLower(domain)] = true
		}
		configured[site.ID] = names
	}
	totals := make(map[protocol.HostKey]protocol.HostMetrics)
	spans := sampleSpans{}
	err = s.scanSamples(ctx, now.Add(-window).UnixMilli(), now.UnixMilli(), "", func(node string, ms int64, raw []byte) error {
		var sample struct {
			LogSkippedBytes int64                  `json:"logSkippedBytes"`
			LogPendingBytes int64                  `json:"logPendingBytes"`
			Hosts           []protocol.HostMetrics `json:"hosts"`
		}
		if err := json.Unmarshal(raw, &sample); err != nil {
			return err
		}
		spans.record(node, ms, sample.LogSkippedBytes, sample.LogPendingBytes)
		for _, observed := range sample.Hosts {
			host := protocol.ConfiguredHost(configured[observed.SiteID], observed.Host)
			if host == "" {
				continue
			}
			sources[observed.SiteID][node] = true
			key := protocol.HostKey{SiteID: observed.SiteID, Host: host}
			sum := totals[key]
			sum.SiteID, sum.Host = key.SiteID, key.Host
			sum.Add(observed)
			totals[key] = sum
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Return quiet configured hosts as well. The coverage distinguishes
	// an idle host from a machine with no samples.
	for siteID, names := range configured {
		for host := range names {
			key := protocol.HostKey{SiteID: siteID, Host: host}
			if _, ok := totals[key]; !ok {
				totals[key] = protocol.HostMetrics{SiteID: siteID, Host: host}
			}
		}
	}
	out := make([]hostReport, 0, len(totals))
	for _, metrics := range totals {
		out = append(out, hostReport{metrics, spans.coverage(sources[metrics.SiteID], now.UnixMilli(), requested, window)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SiteID != out[j].SiteID {
			return out[i].SiteID < out[j].SiteID
		}
		return out[i].Host < out[j].Host
	})
	return out, nil
}
