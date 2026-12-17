package protocol

import (
	"net/netip"
	"slices"
)

const AutoBanCapability = "auto-ban"
const AutoBanScopeCapability = "auto-ban-scope"
const ScanCapability = "auto-ban-scan"
const SensitiveScan = "sensitive"
const MissingScan = "scan404"
const MaxScanPaths = 32
const MaxAutoBanHits = 64

// AutoBanPolicy is sent with the heartbeat. Collecting failures doesn't require
// reloading Nginx. Every save rotates rule IDs to invalidate queued older hits.
type AutoBanPolicy struct {
	Mode   string        `json:"mode"`
	Since  int64         `json:"since"`
	Exempt []string      `json:"exempt"`
	Rules  []AutoBanRule `json:"rules"`
	// Derived from the installed snapshot for machine-wide rules only.
	SiteProxies map[string]bool `json:"siteProxies,omitempty"`
	ExemptHosts []string        `json:"exemptHosts,omitempty"`
}

type AutoBanRule struct {
	Scan      string   `json:"scan,omitempty"`
	ID        string   `json:"id"`
	Scope     string   `json:"scope,omitempty"`
	NodeIDs   []string `json:"nodeIds,omitempty"`
	SiteID    string   `json:"siteId"`
	Domain    string   `json:"domain"`
	Source    string   `json:"source"`
	Path      string   `json:"path"`
	Codes     []int    `json:"codes"`
	Window    int64    `json:"window"`
	Threshold int      `json:"threshold"`
	Minutes   int      `json:"minutes"`
}

// Only completed windows travel to Master. Timestamps are access-log seconds.
type AutoBanHit struct {
	Sensitive2xx bool   `json:"sensitive2xx,omitempty"`
	RuleID       string `json:"ruleId"`
	Client       string `json:"client"`
	Started      int64  `json:"started"`
	At           int64  `json:"at"`
	Revision     int64  `json:"revision"`
}

// Compile exemptions once per batch instead of reparsing every CIDR for
// every matching access-log line.
func (p AutoBanPolicy) ClientFilter() func(netip.Addr) bool {
	prefixes := make([]netip.Prefix, 0, len(p.Exempt))
	for _, network := range p.Exempt {
		prefix, err := netip.ParsePrefix(network)
		if err != nil {
			return func(netip.Addr) bool { return false }
		}
		prefixes = append(prefixes, prefix)
	}
	return func(ip netip.Addr) bool {
		return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() && !slices.ContainsFunc(prefixes, func(prefix netip.Prefix) bool {
			return prefix.Contains(ip)
		})
	}
}
