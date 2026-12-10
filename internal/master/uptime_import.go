package master

import (
	"database/sql"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

func validateUptimeAssociation(db queryer, c *uptimeConfig) error {
	c.SiteID = strings.TrimSpace(c.SiteID)
	c.Domain = protocol.CanonicalHost(c.Domain)
	if c.SiteID == "" {
		c.Domain = ""
		return nil
	}
	site, err := load[protocol.Site](db, "site", c.SiteID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && c.Domain != "" && !slices.Contains(site.Domains, c.Domain) {
		return problem(400, "关联的服务或域名不存在")
	}
	return err
}

func importUptimeURL(site protocol.Site, host string) string {
	if !site.Enabled || slices.Contains(site.DisabledDomains, host) || strings.HasPrefix(host, "*.") ||
		(!protocol.HostIP(host).IsValid() && !domainOK(host, false)) {
		return ""
	}
	port, defaultPort, prefix := site.HTTPSPort, 443, "https://"
	if port == 0 {
		port, defaultPort, prefix = site.HTTPPort, 80, "http://"
	}
	if port == 0 {
		return ""
	}
	address := host
	if port != defaultPort {
		address = net.JoinHostPort(host, strconv.Itoa(port))
	} else if protocol.HostIP(host).Is6() {
		address = "[" + host + "]"
	}
	return prefix + address + "/"
}

func (s *Server) importUptime(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Entries    []struct{ SiteID, Domain string } `json:"entries"`
		Group      string                            `json:"group"`
		Interval   int                               `json:"interval"`
		ChannelIDs []string                          `json:"channelIds"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if len(in.Entries) == 0 || len(in.Entries) > 1000 {
		return nil, problem(400, "请选择 1–1000 个域名")
	}
	u := s.uptime
	u.mu.Lock()
	defer u.mu.Unlock()
	byDomain := make(map[string]bool)
	byURL := make(map[string]bool)
	for _, e := range u.entries {
		if e.monitor.SiteID != "" && e.monitor.Domain != "" {
			byDomain[e.monitor.SiteID+"|"+e.monitor.Domain] = true
		}
		if e.monitor.Type == "http" || e.monitor.Type == "keyword" {
			byURL[strings.TrimRight(e.monitor.URL, "/")] = true
		}
	}
	rows := []uptimeMonitor{}
	skipped := 0
	err := transaction(s.db, func(tx *sql.Tx) error {
		base := defaultUptimeConfig()
		base.Group, base.ChannelIDs = in.Group, in.ChannelIDs
		if in.Interval != 0 {
			base.Interval = in.Interval
		}
		if err := setUptimeChannels(tx, &base, true); err != nil {
			return err
		}
		sites := map[string]protocol.Site{}
		for _, item := range in.Entries {
			host := protocol.CanonicalHost(item.Domain)
			key := item.SiteID + "|" + host
			site, found := sites[item.SiteID]
			if !found {
				var err error
				site, err = load[protocol.Site](tx, "site", item.SiteID)
				if errors.Is(err, sql.ErrNoRows) {
					skipped++
					continue
				}
				if err != nil {
					return err
				}
				sites[item.SiteID] = site
			}
			target := importUptimeURL(site, host)
			if target == "" || !slices.Contains(site.Domains, host) || byDomain[key] || byURL[strings.TrimRight(target, "/")] {
				skipped++
				continue
			}
			config := base
			config.SiteID, config.Domain, config.Name, config.URL = site.ID, host, host, target
			if len(host) > 100 {
				config.Name = host[:100]
			}
			if err := config.validate(); err != nil {
				return err
			}
			monitor := uptimeMonitor{uptimeConfig: config, ID: id(), Status: "unknown"}
			if err := put(tx, uptimeKind, monitor.ID, monitor); err != nil {
				return err
			}
			rows = append(rows, monitor)
			byDomain[key], byURL[strings.TrimRight(target, "/")] = true, true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, monitor := range rows {
		u.entries[monitor.ID] = &uptimeEntry{monitor: monitor, minutes: map[int64]uptimeMinute{}, next: jitteredUptime(now, monitor.Interval)}
	}
	return map[string]int{"created": len(rows), "skipped": skipped}, nil
}
