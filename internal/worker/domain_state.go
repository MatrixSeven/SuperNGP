package worker

import (
	"fmt"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

// Keep disabled names in their virtual host, so an exact name does not fall
// through to a separate wildcard proxy. Reject the request before site rewrites.
func renderDomainState(b *strings.Builder, site protocol.Site, index int, challenges map[string][]protocol.Challenge) (plain, tls string, err error) {
	if len(site.DisabledDomains) == 0 {
		return "", "", nil
	}

	disabled := make(map[string]bool, len(site.DisabledDomains))
	for _, domain := range site.DisabledDomains {
		if !slices.Contains(site.Domains, domain) || disabled[domain] {
			return "", "", fmt.Errorf("invalid disabled domain %q", domain)
		}
		disabled[domain] = true
	}

	tls = fmt.Sprintf("$ngp_domain_off_%d", index)
	fallback := 0
	if len(site.Domains) == len(disabled) {
		fallback = 1
	}
	fmt.Fprintf(b, "  map $host %s {\n    hostnames;\n    default %d;\n", tls, fallback)
	for _, domain := range site.Domains {
		value := 0
		if disabled[domain] {
			value = 1
		}
		// Nginx reserves these strings as map parameters. A single-label
		// local server name can still use them if escaped in the map.
		switch domain {
		case "default", "include", "hostnames", "volatile":
			domain = "\\" + domain
		}
		fmt.Fprintf(b, "    %s %d;\n", nginxHost(domain), value)
	}
	b.WriteString("  }\n")

	plain = tls
	for _, domain := range site.Domains {
		for _, challenge := range challenges[strings.ToLower(domain)] {
			if plain == tls {
				plain = fmt.Sprintf("$ngp_domain_http_off_%d", index)
				fmt.Fprintf(b, "  map \"$host:$uri\" %s {\n    default %s;\n", plain, tls)
			}
			fmt.Fprintf(b, "    %s:/.well-known/acme-challenge/%s 0;\n", nginxHost(domain), challenge.Token)
		}
	}
	if plain != tls {
		b.WriteString("  }\n")
	}
	return plain, tls, nil
}
