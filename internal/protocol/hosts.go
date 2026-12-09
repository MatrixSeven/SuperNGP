package protocol

import (
	"net/netip"
	"strings"
)

// HostIP accepts IP literals from an ACME identifier or an HTTP Host.
func HostIP(host string) netip.Addr {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func CanonicalHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if ip := HostIP(host); ip.IsValid() {
		return ip.String()
	}
	return host
}

func HasIPHost(hosts []string) bool {
	for _, host := range hosts {
		if HostIP(host).IsValid() {
			return true
		}
	}
	return false
}
