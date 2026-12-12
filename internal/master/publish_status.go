package master

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"super-ngp/internal/protocol"
)

type publishChange struct {
	Fingerprint string   `json:"fingerprint"`
	SiteID      string   `json:"siteId"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Details     []string `json:"details,omitempty"`
}

type publicationPlan struct {
	SyncBytes           int             `json:"syncBytes,omitempty"`
	SyncLimitBytes      int             `json:"syncLimitBytes,omitempty"`
	LargestService      string          `json:"largestService,omitempty"`
	LargestServiceBytes int             `json:"largestServiceBytes,omitempty"`
	NodeID              string          `json:"nodeId"`
	NodeName            string          `json:"nodeName"`
	NodeStatus          string          `json:"nodeStatus"`
	DesiredRevision     int64           `json:"desiredRevision"`
	AppliedRevision     int64           `json:"appliedRevision"`
	Action              string          `json:"action"`
	Reason              string          `json:"reason,omitempty"`
	ApplyError          string          `json:"applyError,omitempty"`
	Changes             []publishChange `json:"changes,omitempty"`
	RuntimeChanged      bool            `json:"runtimeChanged,omitempty"`
	BlacklistAdded      int             `json:"blacklistAdded,omitempty"`
	BlacklistRemoved    int             `json:"blacklistRemoved,omitempty"`
	Token               string          `json:"token,omitempty"`
}

func (s *Server) publishStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	result := []publicationPlan{}
	compact := r.URL.Query().Get("view") == "summary"
	err := transaction(s.db, func(tx *sql.Tx) error {
		var nodes []Node
		if id := r.URL.Query().Get("nodeId"); id != "" {
			n, err := load[Node](tx, "node", id)
			if err != nil {
				return err
			}
			nodes = []Node{n}
		} else {
			var err error
			nodes, err = list[Node](tx, "node")
			if err != nil {
				return err
			}
		}
		read := &publicationRead{Tx: tx, refs: make(map[[2]string]any)}
		for _, n := range nodes {
			if n.RetiredAt != nil {
				continue
			}
			row, _, err := read.plan(n, compact)
			if err != nil {
				return err
			}
			result = append(result, row)
		}
		return nil
	})
	if err != nil || !compact {
		return result, err
	}
	summary := struct {
		Failed  int `json:"failed"`
		Syncing int `json:"syncing"`
		Offline int `json:"offline"`
	}{}
	for _, row := range result {
		switch row.Action {
		case "retry", "blocked":
			summary.Failed++
		case "publish", "sync":
			summary.Syncing++
			if row.NodeStatus != "online" {
				summary.Offline++
			}
		}
	}
	return summary, nil
}

// Keep decoded drafts and their immutable dependencies within this one read
// transaction. A reviewed write gets a fresh view for each target.
type publicationRead struct {
	*sql.Tx
	sites []protocol.Site
	refs  map[[2]string]any
}

func snapshotSites(db queryer) ([]protocol.Site, error) {
	read, ok := db.(*publicationRead)
	if !ok {
		return list[protocol.Site](db, "site")
	}
	if read.sites == nil {
		var err error
		read.sites, err = list[protocol.Site](db, "site")
		return read.sites, err
	}
	return read.sites, nil
}

func snapshotRef[T any](db queryer, kind, id string) (T, error) {
	read, ok := db.(*publicationRead)
	if !ok || read.refs == nil {
		return load[T](db, kind, id)
	}
	key := [2]string{kind, id}
	if ref, found := read.refs[key]; found {
		return ref.(T), nil
	}
	value, err := load[T](db, kind, id)
	if err == nil {
		read.refs[key] = value
	}
	return value, err
}

func preparePublication(tx *sql.Tx, n Node) (publicationPlan, protocol.Snapshot, error) {
	return (&publicationRead{Tx: tx}).plan(n, false)
}

func (tx *publicationRead) plan(n Node, summary bool) (plan publicationPlan, snap protocol.Snapshot, err error) {
	plan = publicationPlan{
		NodeID: n.ID, NodeName: n.Name, NodeStatus: nodeStatus(n).Status,
		DesiredRevision: n.DesiredRevision, AppliedRevision: n.AppliedRevision,
		Action: "unchanged",
	}
	if n.AttemptedRevision == n.DesiredRevision {
		plan.ApplyError = n.ApplyError
	}
	// Invalid configuration must not hide the state of the other machines.
	defer func() {
		var userError *apiError
		if errors.As(err, &userError) {
			plan.Action, plan.Reason, err = "blocked", userError.message, nil
		} else if errors.Is(err, sql.ErrNoRows) {
			plan.Action, plan.Reason, err = "blocked", "找不到配置引用或历史版本", nil
		}
	}()
	if err = guardMigration(tx, n.ID); err != nil {
		return
	}
	if n.recovering() {
		err = problem(409, "机器正在恢复对账，请先核对恢复配置")
		return
	}
	snap, err = build(tx, n.ID, nil)
	if err != nil {
		return
	}
	var desired protocol.Snapshot
	if n.DesiredRevision == 0 {
		if len(snap.Sites) == 0 {
			plan.Reason = "暂无可下发配置"
			return
		}
		// Compare the first publish with an empty machine using the same default runtime settings.
		desired.LogPolicy = snap.LogPolicy
	} else {
		desired, err = revision(tx, n.ID, n.DesiredRevision)
		if err != nil {
			return
		}
	}
	switch {
	case !sameRuntimeConfig(snap, desired):
		snap.Challenges = desired.Challenges
		if _, err = validateRendered(snap); err != nil {
			return
		}
		plan.Action = "publish"
	case plan.ApplyError != "":
		snap = desired
		if err = validateReapply(tx.Tx, n, snap); err != nil {
			return
		}
		plan.Action = "retry"
	case n.DesiredRevision != n.AppliedRevision:
		snap = desired
		plan.Action = "sync"
	default:
		return
	}
	body, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err = plan.checkSize(tx, snap, len(body), summary); err != nil || summary {
		return
	}
	if plan.Action == "publish" {
		plan.Changes, plan.RuntimeChanged = publicationChanges(desired, snap)
		for _, entry := range snap.BlockedSources {
			if !slices.Contains(desired.BlockedSources, entry) {
				plan.BlacklistAdded++
			}
		}
		for _, entry := range desired.BlockedSources {
			if !slices.Contains(snap.BlockedSources, entry) {
				plan.BlacklistRemoved++
			}
		}
	}
	plan.Token = fmt.Sprintf("%s:%d:%d:%x", plan.Action, n.DesiredRevision, n.AppliedRevision, sha256.Sum256(body))
	return
}

func publicationChanges(previous, next protocol.Snapshot) ([]publishChange, bool) {
	var changes []publishChange
	previousIDs := make(map[string]bool, len(previous.Sites))
	nextIDs := make(map[string]bool, len(next.Sites))
	for _, site := range previous.Sites {
		previousIDs[site.ID] = true
	}
	for _, site := range next.Sites {
		nextIDs[site.ID] = true
		after := siteProjection(next, site.ID)
		change := publishChange{SiteID: site.ID, Name: site.Name, Kind: "added", Fingerprint: publicationFingerprint(after)}
		if previousIDs[site.ID] {
			before := siteProjection(previous, site.ID)
			if sameRuntimeConfig(before, after) {
				continue
			}
			change.Kind = "updated"
			change.Details = publicationSiteDetails(before, after)
		}
		changes = append(changes, change)
	}
	for _, site := range previous.Sites {
		if !nextIDs[site.ID] {
			changes = append(changes, publishChange{SiteID: site.ID, Name: site.Name, Kind: "removed", Fingerprint: publicationFingerprint(siteProjection(previous, site.ID))})
		}
	}
	return changes, !sameRuntimeConfig(filterSites(previous, func(protocol.Site) bool { return false }), filterSites(next, func(protocol.Site) bool { return false }))
}

func publicationFingerprint(snap protocol.Snapshot) string {
	snap.Revision = 0
	body, _ := json.Marshal(snap)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func publicationSiteDetails(before, after protocol.Snapshot) []string {
	var details []string
	a, b := before.Sites[0], after.Sites[0]
	if !slices.Equal(a.Domains, b.Domains) || !slices.Equal(a.DisabledDomains, b.DisabledDomains) || !slices.Equal(a.ServerNamePatterns, b.ServerNamePatterns) {
		details = append(details, "域名入口")
	}
	if a.HTTPPort != b.HTTPPort || a.HTTPSPort != b.HTTPSPort || a.HTTP2 != b.HTTP2 || a.IPv6 != b.IPv6 ||
		a.HTTPListenIPv6() != b.HTTPListenIPv6() || a.RedirectHTTPS != b.RedirectHTTPS {
		details = append(details, "监听与跳转")
	}
	if !reflect.DeepEqual(a.Routes, b.Routes) || !reflect.DeepEqual(before.Upstreams, after.Upstreams) {
		details = append(details, "路由或上游")
	}
	if a.CertificateID != b.CertificateID || !reflect.DeepEqual(before.Certificates, after.Certificates) {
		details = append(details, "证书")
	}
	if !reflect.DeepEqual(a.IPAccess, b.IPAccess) || a.AccessPolicyID != b.AccessPolicyID || !reflect.DeepEqual(before.AccessPolicies, after.AccessPolicies) {
		details = append(details, "访问规则")
	}
	if len(details) == 0 {
		details = append(details, "服务设置")
	}
	return details
}

func renderPublishPreview(snap protocol.Snapshot) (string, error) {
	// Stable paths prevent revision numbers and temporary ACME jobs from looking like draft changes.
	snap.Revision, snap.Challenges = 0, nil
	return validateRendered(snap)
}
