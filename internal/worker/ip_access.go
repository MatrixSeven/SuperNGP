package worker

import (
	"fmt"
	"net/netip"
	"strings"

	"super-ngp/internal/protocol"
)

func NormalizeIPAccess(input *protocol.IPAccess) (*protocol.IPAccess, error) {
	if input == nil || input.Mode == "" || input.Mode == "off" {
		return nil, nil
	}
	policy := *input
	switch policy.Mode {
	case "deny", "allow":
	default:
		return nil, fmt.Errorf("请选择黑名单或白名单")
	}
	addresses, err := ipNetworks(policy.Addresses, 1024, false)
	if err != nil {
		return nil, err
	}
	policy.Addresses = addresses
	switch policy.SourceHeader {
	case "":
		policy.TrustedProxies = nil
	case "CF-Connecting-IP", "X-Forwarded-For", "X-Real-IP":
		policy.TrustedProxies, err = ipNetworks(policy.TrustedProxies, 128, true)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("不支持此来源请求头")
	}
	return &policy, nil
}

func ipNetworks(input []string, limit int, trusted bool) ([]string, error) {
	if len(input) == 0 || len(input) > limit {
		return nil, fmt.Errorf("请输入 1–%d 个 IP 或 CIDR 网段", limit)
	}
	result := make([]string, 0, len(input))
	seen := map[string]bool{}
	for _, value := range input {
		value = strings.TrimSpace(value)
		ip, ipErr := netip.ParseAddr(value)
		var prefix netip.Prefix
		if ipErr == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		} else {
			var err error
			prefix, err = netip.ParsePrefix(value)
			if err != nil || prefix.Addr().Is4In6() {
				return nil, fmt.Errorf("无效的 IP 或 CIDR：%q", value)
			}
		}
		if trusted && prefix.Bits() == 0 {
			return nil, fmt.Errorf("请填写实际代理网段，不能信任所有来源")
		}
		network := prefix.Masked().String()
		if !seen[network] {
			result = append(result, network)
			seen[network] = true
		}
	}
	return result, nil
}

func renderIPAccess(b *strings.Builder, policy *protocol.IPAccess, i int, domains []string, challenges map[string][]protocol.Challenge) string {
	blocked := fmt.Sprintf("$ngp_ip_blocked_%d", i)
	fallback, match := 0, 1
	if policy.Mode == "allow" {
		fallback, match = 1, 0
	}
	fmt.Fprintf(b, "  geo %s {\n    default %d;\n", blocked, fallback)
	for _, address := range policy.Addresses {
		fmt.Fprintf(b, "    %s %d;\n", address, match)
	}
	b.WriteString("  }\n")
	if len(challenges) == 0 {
		return blocked
	}
	allowed := map[string]bool{}
	for _, domain := range domains {
		for _, challenge := range challenges[strings.ToLower(domain)] {
			allowed[challenge.Token] = true
		}
	}
	if len(allowed) == 0 {
		return blocked
	}
	// Only the exact, currently installed HTTP-01 challenge is exempt.
	http := fmt.Sprintf("$ngp_ip_http_%d", i)
	fmt.Fprintf(b, "  map $uri %s {\n    default %s;\n", http, blocked)
	for _, domain := range domains {
		for _, challenge := range challenges[strings.ToLower(domain)] {
			if allowed[challenge.Token] {
				fmt.Fprintf(b, "    ~^/[.]well-known/acme-challenge/%s$ 0;\n", challenge.Token)
				delete(allowed, challenge.Token)
			}
		}
	}
	b.WriteString("  }\n")
	return http
}

func renderServerIPAccess(b *strings.Builder, policy *protocol.IPAccess, guard string) {
	for _, proxy := range policy.TrustedProxies {
		fmt.Fprintf(b, "    set_real_ip_from %s;\n", proxy)
	}
	if policy.SourceHeader != "" {
		fmt.Fprintf(b, "    real_ip_header %s;\n    real_ip_recursive on;\n", policy.SourceHeader)
	}
	fmt.Fprintf(b, "    if (%s) { return 403; }\n", guard)
}
