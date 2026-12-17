package worker

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

//go:embed live_rules.lua
var liveLua string

// Offsets into the binary suffix. Sorted, disjoint inclusive ranges let Lua
// search a country list without allocating a table entry for every network.
type ranges struct {
	V4, V6 [2]int
	Invert bool     `json:",omitempty"`
	IDs    []string `json:",omitempty"`
}

type liveSite struct {
	Redirect bool                  `json:",omitempty"`
	Blocks   []protocol.MatchRule  `json:",omitempty"`
	Lists    []protocol.NetworkRef `json:",omitempty"`
	Access   string                `json:",omitempty"`
	Routes   []routeAccess         `json:",omitempty"`
}
type routeAccess struct {
	Path, Policy string
	Exact        bool
}
type liveRules struct {
	Wild     bool
	Revision int64
	Sites    map[string]liveSite
	Sets     map[string]ranges
	Exempt   map[string]bool
	ACME     map[string]bool
	data     []byte
}

func lastIP(p netip.Prefix) netip.Addr {
	b := p.Addr().As16()
	for i := 0; i < p.Addr().BitLen()-p.Bits(); i++ {
		b[15-i/8] |= 1 << (i % 8)
	}
	if p.Addr().Is4() {
		return netip.AddrFrom4([4]byte(b[12:]))
	}
	return netip.AddrFrom16(b)
}

func (g *liveRules) span(t *ranges, lo, hi netip.Addr, id int) {
	if !lo.IsValid() || !hi.IsValid() || lo.Compare(hi) > 0 {
		return
	}
	index := &t.V6
	if lo.Is4() {
		index = &t.V4
	}
	if index[1] == 0 {
		index[0] = len(g.data)
	}
	g.data = append(g.data, lo.AsSlice()...)
	g.data = append(g.data, hi.AsSlice()...)
	if id > 0 {
		g.data = binary.BigEndian.AppendUint32(g.data, uint32(id))
	}
	index[1]++
}

func (g *liveRules) network(dir, digest string) error {
	if _, ok := g.Sets[digest]; ok {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, digest+".geo"))
	if err != nil {
		return err
	}
	defer f.Close()
	var t ranges
	sc := bufio.NewScanner(f)
	// The allow-list file starts with four /1 defaults followed by
	// zero-valued exceptions. Ordinary lists contain only ones.
	start := len(g.data)
	var prev netip.Addr
	for sc.Scan() {
		raw, v, _ := strings.Cut(sc.Text(), " ")
		p, err := netip.ParsePrefix(raw)
		if err != nil || p != p.Masked() || (v != "0;" && v != "1;") {
			return fmt.Errorf("无效的地区或 IP 网段")
		}
		if v == "0;" && !t.Invert {
			if t.V4[1] != 2 || t.V6[1] != 2 {
				return fmt.Errorf("无效的地区默认规则")
			}
			t = ranges{Invert: true}
			g.data = g.data[:start]
			prev = netip.Addr{}
		}
		if t.Invert != (v == "0;") || p.Addr().Compare(prev) <= 0 {
			return fmt.Errorf("IP 数据集未排序或存在重叠")
		}
		prev = lastIP(p)
		g.span(&t, p.Addr(), prev, 0)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	g.Sets[digest] = t
	return nil
}

// Overlapping manual rules use longest-prefix matching, as in nginx geo.
func (g *liveRules) addresses(key string, rules []protocol.BlockedSource, invert bool) error {
	type entry struct {
		p  netip.Prefix
		id string
	}
	var entries []entry
	for _, r := range rules {
		p, err := netip.ParsePrefix(r.CIDR)
		if err != nil {
			return err
		}
		entries = append(entries, entry{p, r.ID})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if n := a.p.Addr().Compare(b.p.Addr()); n != 0 {
			return n
		}
		if n := a.p.Bits() - b.p.Bits(); n != 0 {
			return n
		}
		return strings.Compare(a.id, b.id)
	})
	t := ranges{Invert: invert}
	type active struct {
		last netip.Addr
		id   int
	}
	var stack []active
	var pos netip.Addr
	flush := func(until netip.Addr) {
		for len(stack) > 0 {
			top := stack[len(stack)-1]
			if until.IsValid() && top.last.Compare(until) >= 0 {
				if pos.Compare(until) < 0 {
					g.span(&t, pos, until.Prev(), top.id)
				}
				break
			}
			g.span(&t, pos, top.last, top.id)
			pos = top.last.Next()
			stack = stack[:len(stack)-1]
		}
	}
	for i, e := range entries {
		if i > 0 && entries[i-1].p == e.p {
			continue
		}
		flush(e.p.Addr())
		pos = e.p.Addr()
		if e.id != "" {
			t.IDs = append(t.IDs, "r_"+e.id)
		}
		stack = append(stack, active{lastIP(e.p), len(t.IDs)})
	}
	flush(netip.Addr{})
	g.Sets[key] = t
	return nil
}

func (g *liveRules) access(key string, access *protocol.IPAccess) error {
	var rules []protocol.BlockedSource
	for _, addr := range access.Addresses {
		rules = append(rules, protocol.BlockedSource{CIDR: addr})
	}
	return g.addresses(key, rules, access.Mode == "allow")
}

// Keep the native configuration for rollback. The second render contains
// only directives that actually require nginx to reopen its configuration.
func (r *Runtime) prepareRules(s protocol.Snapshot, dir string) (string, []byte, error) {
	g := liveRules{Revision: s.Revision, Sites: map[string]liveSite{}, Sets: map[string]ranges{}, Exempt: map[string]bool{}, ACME: map[string]bool{}}
	groups := map[string][]protocol.BlockedSource{}
	for _, rule := range s.BlockedSources {
		if strings.HasPrefix(rule.Domain, "*.") {
			g.Wild = true
		}
		key := rule.SiteID + "/" + strings.ToLower(rule.Domain)
		groups[key] = append(groups[key], rule)
	}
	for k, v := range groups {
		if err := g.addresses(k, v, false); err != nil {
			return "", nil, err
		}
	}
	for _, ch := range s.Challenges {
		g.ACME[strings.ToLower(ch.Domain)+"/.well-known/acme-challenge/"+ch.Token] = true
	}
	policies, err := snapshotAccess(s.AccessPolicies)
	if err != nil {
		return "", nil, err
	}
	for id, a := range policies {
		if err := g.access("p:"+id, a); err != nil {
			return "", nil, err
		}
	}
	s.Sites = slices.Clone(s.Sites)
	for i := range s.Sites {
		site := &s.Sites[i]
		if !site.Enabled {
			continue
		}
		v := liveSite{Redirect: site.RedirectHTTPS}
		for _, host := range site.Domains {
			if slices.ContainsFunc(s.BlacklistExemptHosts, func(d string) bool { return strings.EqualFold(d, host) }) {
				g.Exempt[site.ID+"/"+strings.ToLower(host)] = true
			}
		}
		if site.Protection != nil {
			p := *site.Protection
			v.Blocks, v.Lists = p.Blocks, p.Lists
			for _, ref := range v.Lists {
				if err := g.network(dir, ref.Digest); err != nil {
					return "", nil, err
				}
			}
			p.Blocks, p.Lists = nil, nil
			site.Protection = &p
			if p.Rate == nil && p.Maintenance == nil {
				site.Protection = nil
			}
		}
		if a, err := NormalizeIPAccess(site.IPAccess); err != nil {
			return "", nil, err
		} else if a != nil {
			v.Access = "s:" + site.ID
			if err := g.access(v.Access, a); err != nil {
				return "", nil, err
			}
			site.IPAccess = nil
			if a.SourceHeader != "" {
				site.IPAccess = &protocol.IPAccess{SourceHeader: a.SourceHeader, TrustedProxies: a.TrustedProxies}
			}
		}
		if site.AccessPolicyID != "" {
			v.Access = "p:" + site.AccessPolicyID
			site.AccessPolicyID = ""
		}
		if slices.ContainsFunc(site.Routes, func(route protocol.Route) bool { return route.AccessPolicyID != "" }) {
			site.Routes = slices.Clone(site.Routes)
			for j, route := range site.Routes {
				key := v.Access
				if route.AccessPolicyID != "" {
					key = "p:" + route.AccessPolicyID
				}
				v.Routes = append(v.Routes, routeAccess{route.Path, key, route.Match == "exact"})
				site.Routes[j].AccessPolicyID = ""
			}
			slices.SortStableFunc(v.Routes, func(a, b routeAccess) int {
				if a.Exact != b.Exact {
					if a.Exact {
						return -1
					}
					return 1
				}
				return len(b.Path) - len(a.Path)
			})
		}
		g.Sites[site.ID] = v
	}
	s.BlockedSources, s.BlacklistExemptHosts, s.AccessPolicies = nil, nil, nil
	s.Revision = 1
	local := r.local()
	local.liveRules = true
	conf, err := render(s, dir, r.state.Port, r.state.Instance, r.stub, local)
	if err != nil {
		return "", nil, err
	}
	if err = atomicWrite(filepath.Join(dir, "guard.conf"), []byte(conf), 0600); err != nil {
		return "", nil, err
	}
	meta, err := json.Marshal(g)
	if err != nil {
		return "", nil, err
	}
	data := append(append(meta, '\n'), g.data...)
	if len(data) > 31<<20 {
		return "", nil, fmt.Errorf("动态规则超过 31 MiB，请精简 IP 数据集")
	}
	if err = atomicWrite(filepath.Join(dir, "rules.bin"), data, 0600); err != nil {
		return "", nil, err
	}
	// Include certificate and origin CA content even when paths do not change.
	h := sha256.New()
	if err = json.NewEncoder(h).Encode(s); err != nil {
		return "", nil, err
	}
	h.Write([]byte(liveLua))
	return fmt.Sprintf("%x", h.Sum(nil)), data, nil
}

func (r *Runtime) pushRules(data []byte, rev int64) error {
	if err := r.postGuard("/rules", bytes.NewReader(data)); err != nil {
		return err
	}
	if got, ok := r.actual(); !ok || got != rev {
		return fmt.Errorf("动态防护版本未生效")
	}
	return nil
}
