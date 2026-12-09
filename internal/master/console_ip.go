package master

import (
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
)

type consoleIPPolicy struct {
	Allowlist []string `json:"allowlist"`
	prefixes  []netip.Prefix
}

type consoleIPStore struct {
	mu     sync.Mutex
	active atomic.Pointer[consoleIPPolicy]
}

func (s *Server) loadConsoleIP() error {
	saved, err := load[consoleIPPolicy](s.db, "system", "console-ip")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	policy, err := consoleIPRanges(saved.Allowlist)
	if err == nil {
		s.consoleIP.active.Store(policy)
	}
	return err
}

func consoleClientIP(r *http.Request) netip.Addr {
	var value string
	addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if addr != nil && addr.Network() == "unix" {
		// The private systemd socket is reached by the ingress Nginx, which
		// overwrites X-Real-IP. Direct TCP clients use the connection address.
		values := r.Header.Values("X-Real-IP")
		if len(values) == 1 {
			value = values[0]
		}
	} else {
		value, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	ip, _ := netip.ParseAddr(strings.TrimSpace(value))
	return ip.Unmap().WithZone("")
}

func consoleIPRanges(allowlist []string) (*consoleIPPolicy, error) {
	policy := &consoleIPPolicy{Allowlist: []string{}}
	if len(allowlist) > 1024 {
		return nil, problem(400, "控制台白名单最多 1024 条")
	}
	seen := make(map[netip.Prefix]bool, len(allowlist))
	for _, value := range allowlist {
		value = strings.TrimSpace(value)
		var prefix netip.Prefix
		if ip, err := netip.ParseAddr(value); err == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			value, prefix = ip.String(), netip.PrefixFrom(ip, ip.BitLen())
		} else {
			rangeIP, err := netip.ParsePrefix(value)
			if err != nil || rangeIP.Addr().Is4In6() {
				return nil, problem(400, "无效的控制台 IP 或 CIDR：%s", value)
			}
			prefix = rangeIP.Masked()
			value = prefix.String()
		}
		if !seen[prefix] {
			seen[prefix] = true
			policy.Allowlist = append(policy.Allowlist, value)
			policy.prefixes = append(policy.prefixes, prefix)
		}
	}
	return policy, nil
}

func (ip *consoleIPStore) allowed(r *http.Request) bool {
	policy := ip.active.Load()
	return policy == nil || len(policy.prefixes) == 0 || policy.allows(consoleClientIP(r))
}

func (p *consoleIPPolicy) allows(client netip.Addr) bool {
	if p == nil || len(p.prefixes) == 0 {
		return true
	}
	for _, prefix := range p.prefixes {
		if prefix.Contains(client) {
			return true
		}
	}
	return false
}

func (s *Server) consoleIPRoutes() {
	view := func(policy *consoleIPPolicy, r *http.Request) any {
		allowlist := []string{}
		if policy != nil {
			allowlist = policy.Allowlist
		}
		clientIP := ""
		if ip := consoleClientIP(r); ip.IsValid() {
			clientIP = ip.String()
		}
		return map[string]any{"allowlist": allowlist, "clientIp": clientIP}
	}
	s.route("GET /api/console-access", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return view(s.consoleIP.active.Load(), r), nil
	})
	s.route("PUT /api/console-access", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var input struct {
			Allowlist *[]string `json:"allowlist"`
		}
		if err := read(r, &input); err != nil {
			return nil, err
		}
		if input.Allowlist == nil {
			return nil, problem(400, "请提交控制台 IP 白名单")
		}
		policy, err := consoleIPRanges(*input.Allowlist)
		if err != nil {
			return nil, err
		}
		if !policy.allows(consoleClientIP(r)) {
			return nil, problem(400, "白名单必须包含你当前的访问 IP")
		}
		s.consoleIP.mu.Lock()
		defer s.consoleIP.mu.Unlock()
		if err := put(s.db, "system", "console-ip", policy); err != nil {
			return nil, err
		}
		s.consoleIP.active.Store(policy)
		return view(policy, r), nil
	})
}
