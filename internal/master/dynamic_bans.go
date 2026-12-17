package master

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

func dynamicBansEnabled(n Node) bool {
	return slices.Contains(n.Capabilities, protocol.DynamicBanCapability)
}

func banTag(db queryer) (string, error) {
	tag, err := load[string](db, "system", "ban-tag")
	if errors.Is(err, sql.ErrNoRows) {
		return "0", nil
	}
	return tag, err
}

func dynamicTag(tag string, n Node) string { return fmt.Sprintf("%s/%d", tag, n.AppliedRevision) }

// The regular heartbeat carries only a receipt. Read the site snapshot and
// collect exact IPs only after a blacklist change, restart or config switch.
func dynamicBans(db queryer, n Node, known string) (*protocol.DynamicBans, error) {
	if !dynamicBansEnabled(n) || n.AppliedRevision == 0 {
		return nil, nil
	}
	tag, err := banTag(db)
	if err != nil {
		return nil, err
	}
	out := &protocol.DynamicBans{Tag: dynamicTag(tag, n)}
	if known == out.Tag {
		return nil, nil
	}
	rules, err := queryJSON[blacklistRule](db, "SELECT body FROM objects WHERE kind=? AND json_extract(CAST(body AS TEXT),'$.automatic')=1", blacklistKind)
	if err != nil || len(rules) == 0 {
		return out, err
	}
	snap, err := revision(db, n.ID, n.AppliedRevision)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, r := range rules {
		if r.ExpiresAt != nil && r.ExpiresAt.After(now) && blacklistTarget(n.ID, snap, r) {
			out.Rules = append(out.Rules, protocol.DynamicBan{BlockedSource: r.BlockedSource, Until: r.ExpiresAt.Unix()})
		}
	}
	if len(out.Rules) == 0 {
		return out, nil
	}
	cfg, err := loadAutoBan(db)
	if err != nil {
		return nil, err
	}
	protected := slices.Concat(cfg.Protected, snap.BlacklistExemptHosts)
	for _, site := range snap.Sites {
		if !site.Enabled {
			continue
		}
		for _, d := range site.Domains {
			host := strings.ToLower(d)
			if slices.Contains(protected, host) {
				out.Exempt = append(out.Exempt, site.ID+"/"+host)
			}
			for _, ch := range snap.Challenges {
				if strings.EqualFold(ch.Domain, d) {
					out.Exempt = append(out.Exempt, site.ID+"/"+host+"/.well-known/acme-challenge/"+ch.Token)
				}
			}
		}
	}
	return out, nil
}

// After switching back to native Nginx, reuse the next blacklist batch to
// reinstate any unexpired bans which were only present in shared memory.
func queueNativeBans(tx *sql.Tx, n Node) error {
	if n.AppliedRevision == 0 {
		return nil
	}
	rules, err := queryJSON[blacklistRule](tx, "SELECT body FROM objects WHERE kind=? AND json_extract(CAST(body AS TEXT),'$.automatic')=1", blacklistKind)
	if err != nil || len(rules) == 0 {
		return err
	}
	snap, err := revision(tx, n.ID, n.AppliedRevision)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if !blacklistTarget(n.ID, snap, rule) || slices.Contains(rule.PendingNodes, n.ID) {
			continue
		}
		rule.PendingNodes = append(rule.PendingNodes, n.ID)
		if err := put(tx, blacklistKind, rule.ID, rule); err != nil {
			return err
		}
	}
	return nil
}
