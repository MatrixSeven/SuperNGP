package master

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type logPosition struct {
	CatchingUp bool   `json:"catchingUp,omitempty"`
	Wait       uint8  `json:"wait,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Done       bool   `json:"done,omitempty"`
}

type logQueryInput struct {
	protocol.LogQuery
	NodeIDs   []string               `json:"nodeIds,omitempty"`
	Positions map[string]logPosition `json:"positions,omitempty"`
	StatsOnly bool                   `json:"statsOnly,omitempty"`
}

type logMissing struct {
	NodeID string `json:"nodeId"`
	Error  string `json:"error"`
}

type mergedLogs struct {
	Starts       map[string]logPosition `json:"starts,omitempty"`
	Entries      []protocol.LogEntry    `json:"entries"`
	Positions    map[string]logPosition `json:"positions"`
	More         bool                   `json:"more"`
	Gap          bool                   `json:"gap,omitempty"`
	ScanLimited  bool                   `json:"scanLimited,omitempty"`
	ScannedBytes int64                  `json:"scannedBytes,omitempty"`
	ScannedUntil *time.Time             `json:"scannedUntil,omitempty"`
	Earliest     *time.Time             `json:"earliest,omitempty"`
	Partial      bool                   `json:"partial,omitempty"`
	Missing      []logMissing           `json:"missing,omitempty"`
	Stats        *protocol.LogStats     `json:"stats,omitempty"`
}

func (s *Server) logQuery(_ http.ResponseWriter, r *http.Request) (any, error) {
	in, nodes, err := s.parseLogQuery(r)
	if err != nil {
		return nil, err
	}
	return s.queryLogs(r.Context(), in, nodes), nil
}

func (s *Server) parseLogQuery(r *http.Request) (logQueryInput, []Node, error) {
	var in logQueryInput
	if err := read(r, &in); err != nil {
		return in, nil, err
	}
	q := &in.LogQuery
	q.ID, q.Cursor, q.Traffic, q.ScanStats = "", "", false, false
	q.Page = !q.Follow
	if q.Limit == 0 {
		q.Limit = protocol.MaxLogPageEntries
	}
	if q.Kind == "" {
		q.Kind = "access"
	}
	if len(in.NodeIDs) > 128 || len(in.Positions) > 128 ||
		in.StatsOnly && (q.Follow || len(in.Positions) != 0) ||
		q.Limit < 1 || q.Limit > protocol.MaxLogPageEntries ||
		!slices.Contains([]string{"access", "error", "worker"}, q.Kind) ||
		len(q.Search) > 512 || len(q.PathPrefix) > 2048 || len(q.RequestID) > 128 || len(q.Upstream) > 256 || len(q.UpstreamID) > 100 ||
		len(q.Hosts) > 100 || len(q.Methods) > 16 || len(q.StatusClasses) > 5 ||
		q.Status != 0 && (q.Status < 100 || q.Status > 599) ||
		q.MinDurationMS < 0 || !q.Until.IsZero() && !q.Until.After(q.Since) ||
		!slices.Contains([]string{"", "errors", "5xx", "slow"}, q.Preset) {
		return in, nil, problem(400, "日志查询条件无效")
	}
	if q.Status != 0 {
		q.StatusClasses, q.Preset = nil, ""
	} else if q.Preset != "" {
		q.StatusClasses = nil
	}
	for _, value := range q.StatusClasses {
		if value < 1 || value > 5 {
			return in, nil, problem(400, "日志状态类型无效")
		}
	}
	for i, host := range q.Hosts {
		prefix := ""
		if h, wildcard := strings.CutPrefix(host, "*."); wildcard {
			host, prefix = h, "*."
		}
		host = protocol.NormalizeHost(host)
		if host == "" {
			return in, nil, problem(400, "日志域名筛选无效")
		}
		q.Hosts[i] = prefix + host
	}
	for i, method := range q.Methods {
		if len(method) == 0 || len(method) > 32 {
			return in, nil, problem(400, "HTTP 方法无效")
		}
		q.Methods[i] = strings.ToUpper(method)
	}
	if q.Client != "" {
		ip, addrErr := netip.ParseAddr(q.Client)
		prefix, prefixErr := netip.ParsePrefix(q.Client)
		switch {
		case addrErr == nil:
			q.Client = ip.Unmap().String()
		case prefixErr == nil && !prefix.Addr().Is4In6():
			q.Client = prefix.Masked().String()
		default:
			return in, nil, problem(400, "客户端 IP 或 CIDR 无效")
		}
	}
	for nodeID, pos := range in.Positions {
		if len(pos.Cursor) > protocol.MaxLogCursor || pos.Offset < 0 || pos.Offset > q.Limit ||
			pos.Offset > 0 && pos.Cursor == "" {
			return in, nil, problem(400, "日志分页位置无效")
		}
		if q.Follow {
			// Older Master responses carried a history offset alongside the live cursor.
			in.Positions[nodeID] = logPosition{Cursor: pos.Cursor, CatchingUp: pos.CatchingUp, Wait: pos.Wait}
		}
	}
	ids := in.NodeIDs
	explicit := len(ids) > 0
	if !explicit && q.SiteID != "" {
		site, err := load[protocol.Site](s.db, "site", q.SiteID)
		if err != nil {
			return in, nil, err
		}
		ids, explicit = site.NodeIDs, true
	}
	nodes, err := list[Node](s.db, "node")
	if err != nil {
		return in, nil, err
	}
	if explicit {
		nodes = slices.DeleteFunc(nodes, func(node Node) bool { return !slices.Contains(ids, node.ID) })
	} else {
		nodes = slices.DeleteFunc(nodes, func(node Node) bool { return node.RetiredAt != nil || node.LastSeen.IsZero() })
	}
	if len(nodes) > 128 {
		return in, nil, problem(400, "请选择最多 128 台机器查询日志")
	}
	return in, nodes, nil
}

type machineLogPage struct {
	node     string
	position logPosition
	page     protocol.LogResult
	err      error
}

// Preserve a polling slot for quiet machines. Redistribute the rest to readers
// with backlog, never trimming rows after advancing their live cursors.
func followLimits(limit int, ids []string, positions map[string]logPosition) map[string]int {
	quotas := make(map[string]int, len(ids))
	if len(ids) == 0 {
		return quotas
	}
	if len(ids) > limit {
		slices.SortStableFunc(ids, func(a, b string) int { return int(positions[b].Wait) - int(positions[a].Wait) })
		ids = ids[:limit]
	}
	var hot []string
	for _, id := range ids {
		if positions[id].CatchingUp {
			hot = append(hot, id)
		}
		quotas[id] = 1
	}
	if len(hot) == 0 {
		hot = ids
	}
	for i := 0; i < limit-len(ids); i++ {
		quotas[hot[i%len(hot)]]++
	}
	return quotas
}

func (s *Server) queryLogs(ctx context.Context, in logQueryInput, nodes []Node) mergedLogs {
	result := mergedLogs{
		Entries: []protocol.LogEntry{}, Positions: make(map[string]logPosition, len(nodes)),
	}
	if in.StatsOnly {
		result.Stats = &protocol.LogStats{}
	}
	done := make(chan machineLogPage, len(nodes))
	var requests int
	initialFollow := in.Follow && len(in.Positions) == 0
	var limits map[string]int
	if in.Follow && !initialFollow {
		var ids []string
		for _, n := range nodes {
			if nodeStatus(n).Status == "online" && slices.Contains(n.Capabilities, protocol.LogFollowCapability) {
				ids = append(ids, n.ID)
			}
		}
		limits = followLimits(in.Limit, ids, in.Positions)
	}
	for _, node := range nodes {
		pos := in.Positions[node.ID]
		result.Positions[node.ID] = pos
		if pos.Done {
			continue
		}
		if limits != nil && nodeStatus(node).Status == "online" && slices.Contains(node.Capabilities, protocol.LogFollowCapability) && limits[node.ID] == 0 {
			pos.Wait = uint8(min(int(pos.Wait)+1, 255))
			result.Positions[node.ID] = pos
			result.More = result.More || pos.CatchingUp
			continue
		}
		pos.Wait = 0
		requests++
		go func() {
			q := in.LogQuery
			page := machineLogPage{node: node.ID, position: pos}
			defer func() { done <- page }()
			if nodeStatus(node).Status != "online" {
				page.err = problem(409, "机器尚未在线")
				return
			}
			structured := slices.Contains(node.Capabilities, protocol.LogStructuredCapability)
			if q.Follow && !slices.Contains(node.Capabilities, protocol.LogFollowCapability) ||
				q.Page && !slices.Contains(node.Capabilities, protocol.LogPageCapability) ||
				!structured && (in.StatsOnly || len(q.Hosts) > 0 || len(q.Methods) > 0 || len(q.StatusClasses) > 0 ||
					q.PathPrefix != "" || q.RequestID != "" || q.Client != "" || q.Upstream != "" || q.UpstreamID != "" ||
					q.MinDurationMS > 0 || q.Blocked || q.Follow && (q.Preset != "" || !q.Until.IsZero())) {
				page.err = problem(409, "当前机器需要升级后才能使用该日志查询")
				return
			}
			if q.Follow && !initialFollow {
				// Preserve every returned row and advance each cursor only once.
				q.Limit = limits[node.ID]
			}
			wait, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			q.ID, q.Cursor = id(), pos.Cursor
			q.ScanStats = in.StatsOnly
			page.page, page.err = s.queryNodeLogs(wait, node.ID, q)
		}()
	}
	var pages []machineLogPage
	for i := 0; i < requests; i++ {
		read := <-done
		if read.err != nil {
			_, message := statusOf(read.err)
			result.Missing = append(result.Missing, logMissing{read.node, message})
			result.Partial = true
			continue
		}
		if result.Stats != nil {
			if read.page.Stats == nil {
				result.Stats.Partial = true
			} else {
				result.Stats.Merge(*read.page.Stats)
			}
		} else {
			pages = append(pages, read)
		}
	}
	slices.SortFunc(result.Missing, func(a, b logMissing) int { return strings.Compare(a.NodeID, b.NodeID) })
	if result.Stats != nil {
		result.Stats.Partial = result.Stats.Partial || result.Partial
		result.Stats.Summarize()
	}
	result.merge(pages, in.Limit, in.Follow)
	if !in.Follow && result.Starts != nil {
		for node, pos := range result.Positions {
			if _, ok := result.Starts[node]; !ok {
				// Never introduce a live tail into a pinned history. Keep an
				// existing cursor across temporary disconnects. A node absent
				// at the start needs an explicit refresh to join the snapshot.
				if pos.Cursor == "" {
					pos.Done = true
					result.Positions[node] = pos
				}
				result.Starts[node] = pos
			}
		}
	}
	if initialFollow && len(result.Entries) > in.Limit {
		result.Entries = result.Entries[len(result.Entries)-in.Limit:]
	}
	return result
}

func (out *mergedLogs) merge(pages []machineLogPage, limit int, follow bool) {
	var cutoff *time.Time
	for i := range pages {
		read := &pages[i]
		page, pos := read.page, &read.position
		if pos.Cursor == "" {
			pos.Cursor = page.PageStart
		}
		if page.Gap && !follow {
			pos.Offset = 0
		}
		if !follow {
			if out.Starts == nil {
				out.Starts = make(map[string]logPosition, len(pages))
			}
			out.Starts[read.node] = *pos
		}
		out.Gap = out.Gap || page.Gap
		out.ScanLimited = out.ScanLimited || page.ScanLimited
		out.ScannedBytes += page.ScannedBytes
		if page.Earliest != nil && (out.Earliest == nil || page.Earliest.Before(*out.Earliest)) {
			out.Earliest = page.Earliest
		}
		if page.ScannedUntil != nil {
			if out.ScannedUntil == nil || page.ScannedUntil.After(*out.ScannedUntil) {
				out.ScannedUntil = page.ScannedUntil
			}
			if page.ScanLimited && (cutoff == nil || page.ScannedUntil.After(*cutoff)) {
				cutoff = page.ScannedUntil
			}
		}
		for _, row := range page.Entries[min(pos.Offset, len(page.Entries)):] {
			row.NodeID = read.node
			out.Entries = append(out.Entries, row)
		}
	}
	slices.SortStableFunc(out.Entries, func(a, b protocol.LogEntry) int {
		res := b.Time.Compare(a.Time)
		if follow {
			res = -res
		}
		if res == 0 {
			return strings.Compare(a.NodeID, b.NodeID)
		}
		return res
	})
	if !follow {
		end := min(limit, len(out.Entries))
		// A sparse machine may still have older matches than its scan boundary.
		// Keep other machines' older rows for a later page to preserve ordering.
		if cutoff != nil {
			for i, row := range out.Entries[:end] {
				if row.Time.Before(*cutoff) {
					end = i
					break
				}
			}
		}
		out.Entries = out.Entries[:end]
	}
	consumed := make(map[string]int, len(pages))
	for _, row := range out.Entries {
		consumed[row.NodeID]++
	}
	for _, read := range pages {
		pos := read.position
		if follow {
			// The live cursor already points past every row in the batch.
			// Offsets only apply when replaying a partially consumed history page.
			pos.Offset = 0
			pos.CatchingUp = read.page.More
			if read.page.Cursor != "" {
				pos.Cursor = read.page.Cursor
			}
		} else {
			pos.Offset += consumed[read.node]
			if pos.Offset >= len(read.page.Entries) {
				pos = logPosition{Cursor: read.page.Cursor, Done: !read.page.More}
			}
		}
		out.More = out.More || (follow && read.page.More || !follow && !pos.Done)
		out.Positions[read.node] = pos
	}
	out.Partial = out.Partial || out.Gap
}
