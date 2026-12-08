package protocol

import (
	"net"
	"strings"
)

const MaxHostMetrics = 1024

type HostMetrics struct {
	SiteID    string `json:"siteId"`
	Host      string `json:"host"`
	Requests  int64  `json:"requests"`
	Errors4xx int64  `json:"errors4xx"`
	Errors5xx int64  `json:"errors5xx"`
}

type HostKey struct {
	SiteID string
	Host   string
}

func (m HostMetrics) Key() HostKey {
	return HostKey{SiteID: m.SiteID, Host: m.Host}
}

func (m *HostMetrics) Add(other HostMetrics) {
	m.Requests += other.Requests
	m.Errors4xx += other.Errors4xx
	m.Errors5xx += other.Errors5xx
}

// NormalizeHost groups case, ordinary Host ports and an optional DNS root dot.
func NormalizeHost(authority string) string {
	host := strings.TrimSpace(authority)
	if strings.Contains(host, ":") {
		parsed, _, err := net.SplitHostPort(host)
		if err != nil {
			return ""
		}
		host = parsed
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if len(host) == 0 || len(host) > 253 {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ""
			}
		}
	}
	return host
}

// ConfiguredHost applies exact-name precedence, then the longest leading wildcard.
func ConfiguredHost(configured map[string]bool, host string) string {
	if configured[host] {
		return host
	}
	for i := strings.IndexByte(host, '.'); i >= 0; {
		suffix := "*" + host[i:]
		if configured[suffix] {
			return suffix
		}
		next := strings.IndexByte(host[i+1:], '.')
		if next < 0 {
			break
		}
		i += next + 1
	}
	return ""
}
