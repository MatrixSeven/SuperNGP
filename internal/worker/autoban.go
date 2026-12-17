package worker

import (
	"hash/maphash"
	"net/netip"
	"net/url"
	"path"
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
	paths        []uint64
	sensitive2xx bool
}

type autoBanCounter struct {
	policy    *protocol.AutoBanPolicy
	eligible  func(netip.Addr) bool
	metrics   *protocol.Metrics
	windows   map[autoBanKey]autoBanWindow
	revision  int64
	sensitive bool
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
	return &autoBanCounter{policy: p, eligible: p.ClientFilter(), metrics: m, windows: next, revision: r.state.Revision,
		sensitive: slices.ContainsFunc(p.Rules, func(r protocol.AutoBanRule) bool { return r.Scan == protocol.SensitiveScan })}
}

type banEvent struct {
	Time, Client, Peer, Path, Protection string
	Revision                             int64
}

var scanSeed = maphash.MakeSeed()

func scanPath(raw string) string {
	raw, _, _ = strings.Cut(raw, "?")
	if decoded, err := url.PathUnescape(raw); err == nil {
		raw = decoded
	}
	return path.Clean(strings.ToLower(raw))
}

func sensitivePath(p string) bool {
	name := path.Base(p)
	if name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, ".env-") || strings.HasPrefix(name, ".env_") {
		return true
	}
	switch name {
	case "wp-login.php", "xmlrpc.php", "wp-config.php", "phpinfo.php", "id_rsa":
		return true
	}
	return strings.HasSuffix(p, "/.git/config") || strings.HasSuffix(p, "/.git/head") ||
		strings.HasSuffix(p, "/.aws/credentials") || strings.HasSuffix(p, "/.ssh/authorized_keys") ||
		strings.HasSuffix(p, "/actuator/env") || strings.HasSuffix(p, "/phpunit/util/php/eval-stdin.php")
}

func staticAsset(p string) bool {
	switch path.Ext(p) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".avif", ".ico", ".css", ".js", ".mjs", ".map", ".woff", ".woff2", ".ttf", ".eot", ".otf", ".glb", ".gltf", ".mp3", ".mp4", ".webm":
		return true
	}
	return false
}

func (c *autoBanCounter) observe(site, host string, code int, event banEvent) {
	if len(c.metrics.AutoBanHits) >= protocol.MaxAutoBanHits || event.Revision != c.revision || event.Protection != "" ||
		event.Path == "" || strings.HasPrefix(event.Path, "/.well-known/acme-challenge/") || slices.Contains(c.policy.ExemptHosts, host) {
		return
	}
	var ip netip.Addr
	var at int64
	var restored, sensitive bool
	var normalized string
	for _, rule := range c.policy.Rules {
		if rule.Scan == "" {
			if !slices.Contains(rule.Codes, code) || !strings.HasPrefix(event.Path, rule.Path) {
				continue
			}
		} else {
			if rule.Scan == protocol.MissingScan && code != 404 {
				continue
			}
			if normalized == "" {
				normalized = scanPath(event.Path)
				sensitive = sensitivePath(normalized)
			}
			switch rule.Scan {
			case protocol.SensitiveScan:
				if !sensitive {
					continue
				}
			case protocol.MissingScan:
				if staticAsset(normalized) {
					continue
				}
			default:
				continue
			}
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
			when, err := time.Parse(time.RFC3339, event.Time)
			at = when.Unix()
			if err != nil || at < c.policy.Since || when.After(c.metrics.Time) {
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
		if restored != proxy {
			continue
		}
		key := autoBanKey{rule.ID, ip}
		w, seen := c.windows[key]
		if !seen && len(c.windows) >= maxAutoBanCounters || at < w.started || at+rule.Window <= c.metrics.Time.Unix() {
			continue
		}
		if at >= w.end {
			w = autoBanWindow{started: at, end: at + rule.Window}
		}
		if w.count >= rule.Threshold {
			continue
		}
		if rule.Scan != "" {
			if rule.Scan == protocol.SensitiveScan && code/100 == 2 && !w.sensitive2xx {
				w.sensitive2xx = true
				c.windows[key] = w
			}
			// Keep only distinct fingerprints up to the threshold, never URLs or query strings.
			fingerprint := maphash.String(scanSeed, normalized)
			if len(w.paths) >= protocol.MaxScanPaths || slices.Contains(w.paths, fingerprint) {
				continue
			}
			w.paths = append(w.paths, fingerprint)
		}
		w.count++
		c.windows[key] = w
		if w.count == rule.Threshold {
			c.metrics.AutoBanHits = append(c.metrics.AutoBanHits, protocol.AutoBanHit{
				RuleID: rule.ID, Sensitive2xx: w.sensitive2xx, Client: ip.String(), Started: w.started, At: at, Revision: c.revision,
			})
			if len(c.metrics.AutoBanHits) >= protocol.MaxAutoBanHits {
				return
			}
		}
	}
}
