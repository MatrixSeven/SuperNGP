package worker

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

// A concrete hostname may be covered by a configured wildcard. A wildcard
// selection itself must name a configured wildcard explicitly.
func BlacklistCovers(domains []string, domain string) bool {
	for _, configured := range domains {
		if strings.EqualFold(configured, domain) {
			return true
		}
		if strings.HasPrefix(configured, "*.") && !strings.HasPrefix(domain, "*.") && strings.HasSuffix(strings.ToLower(domain), strings.ToLower(configured[1:])) {
			return true
		}
	}
	return false
}

type blacklistGroup struct {
	domain  string
	blocked string
}

type blacklistGuards struct {
	global string
	sites  map[string][]blacklistGroup
	exempt []string
}

func renderBlacklist(b *strings.Builder, rules []protocol.BlockedSource, exempt []string) (blacklistGuards, error) {
	type groupKey struct{ siteID, domain string }
	groups := make(map[groupKey]map[string]string)
	var order []groupKey
	ids := make(map[string]bool)
	for _, rule := range rules {
		if !identifier.MatchString(rule.ID) || ids[rule.ID] || (rule.SiteID == "") != (rule.Domain == "") {
			return blacklistGuards{}, fmt.Errorf("无效的黑名单规则 ID 或作用范围")
		}
		if rule.Domain != "" && (!identifier.MatchString(rule.SiteID) || !validDomain(rule.Domain)) {
			return blacklistGuards{}, fmt.Errorf("无效的黑名单域名 %q", rule.Domain)
		}
		prefix, err := netip.ParsePrefix(rule.CIDR)
		if err != nil || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return blacklistGuards{}, fmt.Errorf("无效的黑名单网段 %q", rule.CIDR)
		}
		ids[rule.ID] = true
		key := groupKey{rule.SiteID, rule.Domain}
		if groups[key] == nil {
			order = append(order, key)
			groups[key] = make(map[string]string)
		}
		address := prefix.String()
		if existing := groups[key][address]; existing == "" || rule.ID < existing {
			groups[key][address] = rule.ID
		}
	}
	for _, domain := range exempt {
		if !validDomain(domain) || strings.HasPrefix(domain, "*.") {
			return blacklistGuards{}, fmt.Errorf("无效的黑名单豁免域名 %q", domain)
		}
	}
	result := blacklistGuards{sites: make(map[string][]blacklistGroup), exempt: exempt}
	for i, key := range order {
		if slices.ContainsFunc(exempt, func(domain string) bool { return strings.EqualFold(domain, key.domain) }) {
			continue
		}
		blocked := fmt.Sprintf("$ngp_blacklist_ip_%d", i)
		addresses := make([]string, 0, len(groups[key]))
		for address := range groups[key] {
			addresses = append(addresses, address)
		}
		slices.Sort(addresses)
		fmt.Fprintf(b, "  geo %s {\n    default 0;\n", blocked)
		for _, address := range addresses {
			fmt.Fprintf(b, "    %s r_%s;\n", address, groups[key][address])
		}
		b.WriteString("  }\n")
		if key.domain == "" {
			result.global = blocked
			continue
		}
		host := fmt.Sprintf("$ngp_blacklist_host_%d", i)
		fmt.Fprintf(b, "  map $host %s {\n    hostnames;\n    default 0;\n    %s %s;\n  }\n", host, mapHostname(key.domain), blocked)
		result.sites[key.siteID] = append(result.sites[key.siteID], blacklistGroup{key.domain, host})
	}
	return result, nil
}

func mapHostname(domain string) string {
	switch strings.ToLower(domain) {
	case "default", "include", "hostnames", "volatile":
		return "\\" + domain
	}
	return nginxHost(domain)
}

func (g blacklistGuards) guards(b *strings.Builder, site protocol.Site, index int, challenges map[string][]protocol.Challenge) (plain, tls []string) {
	if g.global != "" {
		tls = append(tls, g.global)
	}
	for _, group := range g.sites[site.ID] {
		if BlacklistCovers(site.Domains, group.domain) {
			tls = append(tls, group.blocked)
		}
	}
	// Exempt the control host only inside a vhost that actually names it.
	// An unrelated default server must not accept the same Host as a bypass.
	var protected []string
	for _, domain := range g.exempt {
		if slices.ContainsFunc(site.Domains, func(name string) bool { return strings.EqualFold(name, domain) }) {
			protected = append(protected, domain)
		}
	}
	for i, blocked := range tls {
		if len(protected) != 0 {
			protectedGuard := fmt.Sprintf("$ngp_blacklist_control_%d_%d", index, i)
			fmt.Fprintf(b, "  map $host %s {\n    default %s;\n", protectedGuard, blocked)
			for _, domain := range protected {
				fmt.Fprintf(b, "    %s 0;\n", mapHostname(domain))
			}
			b.WriteString("  }\n")
			blocked, tls[i] = protectedGuard, protectedGuard
		}
		guard := blocked
		for _, domain := range site.Domains {
			for _, challenge := range challenges[strings.ToLower(domain)] {
				if guard == blocked {
					guard = fmt.Sprintf("$ngp_blacklist_http_%d_%d", index, i)
					fmt.Fprintf(b, "  map \"$host:$uri\" %s {\n    default %s;\n", guard, blocked)
				}
				fmt.Fprintf(b, "    ~^%s:/[.]well-known/acme-challenge/%s$ 0;\n", regexp.QuoteMeta(strings.ToLower(domain)), challenge.Token)
			}
		}
		if guard != blocked {
			b.WriteString("  }\n")
		}
		plain = append(plain, guard)
	}
	return plain, tls
}
