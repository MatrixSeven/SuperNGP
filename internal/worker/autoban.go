package worker

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const maxAutoBanCounters = 16384

type autoBanKey struct {
	rule string
	ip   netip.Addr
}

type autoBanWindow struct {
	started, end int64
	count        int
}

type autoBanCounter struct {
	policy   *protocol.AutoBanPolicy
	eligible func(netip.Addr) bool
	metrics  *protocol.Metrics
	windows  map[autoBanKey]autoBanWindow
	revision int64
}

func (s *sampler) autoBanCounter(r *Runtime, m *protocol.Metrics) *autoBanCounter {
	p := r.autoBan
	if p == nil || p.Mode == "off" || !r.state.LogPolicy.Enabled {
		s.autoBan = nil
		return nil
	}
	// capture works on a shallow sampler copy. Never advance the counts in
	// the original until both log cursors and pending hits commit successfully.
	next := make(map[autoBanKey]autoBanWindow, len(s.autoBan))
	for key, w := range s.autoBan {
		if w.started >= p.Since && w.end > m.Time.Unix() {
			next[key] = w
		}
	}
	s.autoBan = next
	return &autoBanCounter{p, p.ClientFilter(), m, next, r.state.Revision}
}

func (c *autoBanCounter) observe(site, host string, code int, raw []byte) {
	if len(c.metrics.AutoBanHits) >= protocol.MaxAutoBanHits || slices.Contains(c.policy.ExemptHosts, host) {
		return
	}
	var event struct {
		Time                           time.Time
		Client, Peer, Path, Protection string
		Revision                       int64
	}
	var ip netip.Addr
	var restored bool
	for _, rule := range c.policy.Rules {
		if !slices.Contains(rule.Codes, code) {
			continue
		}
		proxy := rule.Source == "proxy"
		if rule.Scope == "nodes" || rule.Scope == "global" {
			var known bool
			proxy, known = c.policy.SiteProxies[site]
			if !known {
				continue
			}
		} else if rule.SiteID != site || rule.Domain != host {
			continue
		}
		if !ip.IsValid() {
			// client is Nginx's effective remote_addr. No request header is
			// interpreted as an address here, even when a rule trusts a proxy.
			if json.Unmarshal(raw, &event) != nil || event.Revision != c.revision || event.Protection != "" ||
				event.Time.Unix() < c.policy.Since || event.Time.After(c.metrics.Time) ||
				strings.HasPrefix(event.Path, "/.well-known/acme-challenge/") {
				return
			}
			ip, _ = netip.ParseAddr(event.Client)
			ip = ip.Unmap()
			peer, err := netip.ParseAddr(event.Peer)
			if err != nil || !c.eligible(ip) {
				return
			}
			restored = peer.Unmap() != ip
		}
		if restored != proxy || !strings.HasPrefix(event.Path, rule.Path) {
			continue
		}
		key := autoBanKey{rule.ID, ip}
		w, seen := c.windows[key]
		at := event.Time.Unix()
		if !seen && len(c.windows) >= maxAutoBanCounters || at < w.started || at+rule.Window <= c.metrics.Time.Unix() {
			continue
		}
		if at >= w.end {
			w = autoBanWindow{started: at, end: at + rule.Window}
		}
		if w.count >= rule.Threshold {
			continue
		}
		w.count++
		c.windows[key] = w
		if w.count == rule.Threshold {
			c.metrics.AutoBanHits = append(c.metrics.AutoBanHits, protocol.AutoBanHit{
				RuleID: rule.ID, Client: ip.String(), Started: w.started, At: at, Revision: c.revision,
			})
			if len(c.metrics.AutoBanHits) >= protocol.MaxAutoBanHits {
				return
			}
		}
	}
}
