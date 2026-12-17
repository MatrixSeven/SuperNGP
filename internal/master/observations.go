package master

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type logJob struct {
	node     string
	query    protocol.LogQuery
	result   chan protocol.LogResult
	queuedAt time.Time
}

func (s *Server) observationRoutes() {
	s.route("GET /api/nodes/{id}/logs", true, s.requestLogs)
	s.route("POST /api/nodes/{id}/logs/follow", true, s.requestLogs)
	s.route("POST /api/nodes/{id}/logs/page", true, s.requestLogs)
	s.route("POST /api/logs/query", true, s.logQuery)
	s.route("GET /api/nodes/{id}/metrics", true, s.nodeMetrics)
	s.conditionalRoute("GET /api/metrics/series", s.metricsSeries)
	s.conditionalRoute("GET /api/reports", s.reports)
	s.alertRoutes()
	s.retentionRoutes()
}
func (s *Server) requestLogs(_ http.ResponseWriter, r *http.Request) (any, error) {
	node := r.PathValue("id")
	n, err := load[Node](s.db, "node", node)
	if err != nil {
		return nil, err
	}
	if nodeStatus(n).Status != "online" {
		return nil, problem(409, "Worker 尚未在线")
	}
	q := r.URL.Query()
	query := protocol.LogQuery{ID: id(), Kind: q.Get("kind"), SiteID: q.Get("service"), Search: q.Get("search"), Limit: 100}
	if r.Method == http.MethodPost {
		query.Page = strings.HasSuffix(r.Pattern, "/page")
		query.Follow = !query.Page
		if query.Page && !slices.Contains(n.Capabilities, protocol.LogPageCapability) {
			return nil, problem(409, "当前机器需要升级后才能按页查询日志")
		}
		if query.Follow && !slices.Contains(n.Capabilities, protocol.LogFollowCapability) {
			return nil, problem(409, "当前机器需要升级后才能实时跟随日志")
		}
		var in struct {
			Cursor string `json:"cursor"`
		}
		if err := read(r, &in); err != nil {
			return nil, err
		}
		if len(in.Cursor) > protocol.MaxLogCursor {
			return nil, problem(400, "日志游标无效")
		}
		query.Cursor = in.Cursor
	}
	if query.Kind == "" {
		query.Kind = "access"
	}
	if !slices.Contains([]string{"access", "error", "worker"}, query.Kind) || len(query.Search) > 512 {
		return nil, problem(400, "日志类型或搜索条件无效")
	}
	if v := q.Get("limit"); v != "" {
		query.Limit, err = strconv.Atoi(v)
		if err != nil || query.Limit < 1 || query.Limit > 500 {
			return nil, problem(400, "条数应在 1 到 500 之间")
		}
	}
	if v := q.Get("since"); v != "" {
		query.Since, err = time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return nil, problem(400, "日志起始时间无效")
		}
	}
	if query.Page && query.Limit > protocol.MaxLogPageEntries {
		return nil, problem(400, "按页查询每页最多 100 条")
	}
	query.Preset = q.Get("preset")
	query.CurrentFile = query.Page && q.Get("scope") == "current"
	if v := q.Get("status"); v != "" {
		if v == "5xx" {
			query.Preset = "5xx"
		} else {
			query.Status, err = strconv.Atoi(v)
			if err != nil || query.Status < 100 || query.Status > 599 {
				return nil, problem(400, "状态码无效")
			}
			query.Preset = ""
		}
	}
	if !slices.Contains([]string{"", "errors", "5xx", "slow"}, query.Preset) || query.Preset != "" && query.Kind != "access" {
		return nil, problem(400, "日志筛选方式无效")
	}
	if v := q.Get("until"); v != "" {
		query.Until, err = time.Parse(time.RFC3339Nano, v)
		if err != nil || !query.Until.After(query.Since) {
			return nil, problem(400, "日志结束时间无效")
		}
	}
	if q.Get("detail") == "traffic" {
		if query.Follow || query.Page || query.Kind != "access" || query.Since.IsZero() {
			return nil, problem(400, "响应流量明细需要指定访问日志的时间范围")
		}
		query.Until, err = time.Parse(time.RFC3339Nano, q.Get("until"))
		if err != nil || !query.Until.After(query.Since) || query.Until.Sub(query.Since) > 90*24*time.Hour {
			return nil, problem(400, "响应流量明细的时间范围无效")
		}
		if !slices.Contains(n.Capabilities, protocol.TrafficDetailCapability) {
			return nil, problem(409, "当前 Worker 需要升级后才能查询响应流量明细")
		}
		query.Traffic = true
	}
	result, err := s.queryNodeLogs(r.Context(), node, query)
	if err != nil {
		return nil, err
	}
	switch {
	case query.Traffic:
		return result.Traffic, nil
	case query.Page || query.Follow:
		result.ID = ""
		return result, nil
	default:
		return result.Entries, nil
	}
}

func (s *Server) queryNodeLogs(ctx context.Context, node string, query protocol.LogQuery) (protocol.LogResult, error) {
	if ctx.Err() != nil {
		return protocol.LogResult{}, problem(408, "日志请求已取消")
	}
	job := &logJob{node: node, query: query, result: make(chan protocol.LogResult, 1), queuedAt: time.Now()}
	s.logMu.Lock()
	if len(s.logs) >= 128 {
		s.logMu.Unlock()
		return protocol.LogResult{}, problem(429, "请等待正在查询的日志")
	}
	s.logs[query.ID] = job
	s.logMu.Unlock()
	defer func() { s.logMu.Lock(); delete(s.logs, query.ID); s.logMu.Unlock() }()
	s.wake(node)
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case result := <-job.result:
		if result.Error != "" {
			return protocol.LogResult{}, problem(502, "机器读取日志失败：%s", result.Error)
		}
		if query.Traffic {
			if result.Traffic == nil {
				return protocol.LogResult{}, problem(502, "机器未返回响应流量明细")
			}
			return result, nil
		}
		if result.Entries == nil {
			result.Entries = []protocol.LogEntry{}
		}
		if query.Page {
			if len(result.Entries) > query.Limit || len(result.Cursor) > protocol.MaxLogCursor || len(result.PageStart) > protocol.MaxLogCursor ||
				result.More != (result.Cursor != "") || result.More && result.Cursor == query.Cursor || query.Cursor == "" && result.PageStart == "" {
				return protocol.LogResult{}, problem(502, "机器未返回有效的日志分页结果")
			}
		} else if query.Follow {
			if len(result.Entries) > query.Limit || len(result.Cursor) > protocol.MaxLogCursor || query.Cursor == "" && result.Cursor == "" {
				return protocol.LogResult{}, problem(502, "机器未返回有效的增量日志结果")
			}
		} else if len(result.Entries) > query.Limit {
			result.Entries = result.Entries[:query.Limit]
		}
		if query.Kind == "access" {
			s.geoIP.locate(result.Entries)
		}
		slices.SortStableFunc(result.Entries, func(a, b protocol.LogEntry) int {
			if query.Follow {
				return a.Time.Compare(b.Time)
			}
			return b.Time.Compare(a.Time)
		})
		return result, nil
	case <-timer.C:
		return protocol.LogResult{}, problem(504, "等待机器返回日志超时")
	case <-ctx.Done():
		return protocol.LogResult{}, problem(408, "日志请求已取消")
	case <-s.ctx.Done():
		return protocol.LogResult{}, problem(503, "Master 正在关闭")
	}
}
func (s *Server) nextLog(node string, readingPage bool) *protocol.LogQuery {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	var next *logJob
	for _, job := range s.logs {
		if job.node == node && !(readingPage && job.query.Page) && (next == nil || job.queuedAt.Before(next.queuedAt)) {
			next = job
		}
	}
	if next == nil {
		return nil
	}
	q := next.query
	return &q
}
func (s *Server) finishLog(node string, result protocol.LogResult) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	job := s.logs[result.ID]
	if job == nil || job.node != node {
		return
	}
	select {
	case job.result <- result:
	default:
	}
	delete(s.logs, result.ID)
}
func reportRange(r *http.Request) (time.Duration, error) {
	switch r.URL.Query().Get("range") {
	case "1h":
		return time.Hour, nil
	case "", "24h":
		return 24 * time.Hour, nil
	case "30d":
		return 30 * 24 * time.Hour, nil
	case "90d":
		return 90 * 24 * time.Hour, nil
	case "7d":
		return 7 * 24 * time.Hour, nil
	default:
		return 0, problem(400, "时间范围无效")
	}
}
func (s *Server) nodeMetrics(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, e := reportRange(r)
	if e != nil {
		return nil, e
	}
	node := r.PathValue("id")
	if _, e := load[Node](s.db, "node", node); e != nil {
		return nil, e
	}
	now := time.Now()
	// Merge into 600 chart buckets. Counters add, while gauges use their latest reading.
	samples := []protocol.Metrics{}
	var prev int64 = -1
	var bucket map[string]int
	e = s.scanSamples(r.Context(), now.Add(-d).UnixMilli(), now.UnixMilli(), node, func(_ string, _ int64, b []byte) error {
		var m protocol.Metrics
		if e := json.Unmarshal(b, &m); e != nil {
			return e
		}
		k := m.Time.UnixMilli() / max(int64(1), d.Milliseconds()/600)
		if k != prev {
			samples = append(samples, protocol.Metrics{})
			prev = k
			bucket = map[string]int{}
		}
		dst := &samples[len(samples)-1]
		dst.Time, dst.CPUPercent, dst.MemoryPercent, dst.Connections = m.Time, m.CPUPercent, m.MemoryPercent, m.Connections
		dst.Requests += m.Requests
		for _, v := range m.Sites {
			idx, ok := bucket[v.SiteID]
			if !ok {
				idx = len(dst.Sites)
				bucket[v.SiteID] = idx
				dst.Sites = append(dst.Sites, protocol.SiteMetrics{SiteID: v.SiteID})
			}
			sm := &dst.Sites[idx]
			sm.Requests += v.Requests
			sm.Errors4xx += v.Errors4xx
			sm.Errors5xx += v.Errors5xx
			sm.Bytes += v.Bytes
			sm.SumLatencyMS += v.SumLatencyMS
		}
		return nil
	})
	return samples, e
}

type seriesPoint struct {
	Time          int64   `json:"t"`
	QPS           float64 `json:"qps"`
	Requests      int64   `json:"requests"`
	Errors4xx     int64   `json:"errors4xx"`
	Errors5xx     int64   `json:"errors5xx"`
	AvgLatencyMS  float64 `json:"avgLatencyMs"`
	Bytes         int64   `json:"bytes"`
	CPUPercent    float64 `json:"cpuPercent"`
	MemoryPercent float64 `json:"memoryPercent"`
	Connections   int64   `json:"connections"`
}

func (s *Server) metricsSeries(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, e := reportRange(r)
	if e != nil {
		return nil, e
	}
	group := r.URL.Query().Get("group")
	if group == "" {
		group = "cluster"
	}
	if group != "cluster" && group != "node" && group != "machine" && group != "service" && group != "host" {
		return nil, problem(400, "分组无效")
	}
	targetID := r.URL.Query().Get("id")
	host := strings.ToLower(r.URL.Query().Get("host"))
	var configuredHosts map[string]bool
	if group == "host" {
		if targetID == "" || host == "" {
			return nil, problem(400, "域名趋势需要服务和域名")
		}
		site, err := load[protocol.Site](s.db, "site", targetID)
		if err != nil {
			return nil, err
		}
		configuredHosts = make(map[string]bool, len(site.Domains))
		for _, domain := range site.Domains {
			configuredHosts[strings.ToLower(domain)] = true
		}
		if !configuredHosts[host] {
			return []seriesPoint{}, nil
		}
	}

	allowedWorkers := map[string]bool{}
	if group == "node" && targetID != "" {
		allowedWorkers[targetID] = true
	} else if group == "machine" && targetID != "" {
		nodes, err := list[Node](s.db, "node")
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if machineID(n) == targetID {
				allowedWorkers[n.ID] = true
			}
		}
		if len(allowedWorkers) == 0 {
			return []seriesPoint{}, nil
		}
	}

	now := time.Now()
	worker := ""
	if group == "node" {
		worker = targetID
	} else if group == "service" {
		worker = r.URL.Query().Get("nodeId")
	}
	policy, err := retention(s.db)
	if err != nil {
		return nil, err
	}
	d = min(d, time.Duration(policy.Days)*24*time.Hour)
	bucketMS := max(int64(1000), d.Milliseconds()/180)
	type agg struct {
		t           int64
		requests    int64
		e4          int64
		e5          int64
		bytes       int64
		sumLatency  float64
		latencyReqs int64
		cpuSum      float64
		memSum      float64
		gaugeCount  int64
		workerConn  map[string]int64
	}
	buckets := map[int64]*agg{}
	var keys []int64
	e = s.scanSamples(r.Context(), now.Add(-d).UnixMilli(), now.UnixMilli(), worker, func(workerID string, _ int64, b []byte) error {
		var m protocol.Metrics
		if len(allowedWorkers) > 0 && !allowedWorkers[workerID] {
			return nil
		}
		if e := json.Unmarshal(b, &m); e != nil {
			return e
		}
		ts := m.Time.UnixMilli()
		k := ts / bucketMS
		a := buckets[k]
		if a == nil {
			a = &agg{t: ts, workerConn: map[string]int64{}}
			buckets[k] = a
			keys = append(keys, k)
		}
		if ts > a.t {
			a.t = ts
		}
		if group == "host" {
			for _, observed := range m.Hosts {
				if observed.SiteID == targetID && protocol.ConfiguredHost(configuredHosts, observed.Host) == host {
					a.requests += observed.Requests
					a.e4 += observed.Errors4xx
					a.e5 += observed.Errors5xx
				}
			}
		} else if group == "service" {
			for _, sm := range m.Sites {
				if targetID != "" && sm.SiteID != targetID {
					continue
				}
				a.requests += sm.Requests
				a.e4 += sm.Errors4xx
				a.e5 += sm.Errors5xx
				a.bytes += sm.Bytes
				a.sumLatency += sm.SumLatencyMS
				a.latencyReqs += sm.Requests
			}
		} else {
			a.requests += m.Requests
			a.cpuSum += m.CPUPercent
			a.memSum += m.MemoryPercent
			a.gaugeCount++
			a.workerConn[workerID] = m.Connections
			for _, sm := range m.Sites {
				a.e4 += sm.Errors4xx
				a.e5 += sm.Errors5xx
				a.bytes += sm.Bytes
				a.sumLatency += sm.SumLatencyMS
				a.latencyReqs += sm.Requests
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	slices.Sort(keys)
	bucketSec := float64(bucketMS) / 1000.0
	out := make([]seriesPoint, 0, len(keys))
	for _, k := range keys {
		a := buckets[k]
		p := seriesPoint{
			Time:      a.t,
			QPS:       float64(a.requests) / bucketSec,
			Requests:  a.requests,
			Errors4xx: a.e4,
			Errors5xx: a.e5,
			Bytes:     a.bytes,
		}
		if a.latencyReqs > 0 {
			p.AvgLatencyMS = a.sumLatency / float64(a.latencyReqs)
		}
		if a.gaugeCount > 0 {
			p.CPUPercent = a.cpuSum / float64(a.gaugeCount)
			p.MemoryPercent = a.memSum / float64(a.gaugeCount)
		}
		for _, c := range a.workerConn {
			p.Connections += c
		}
		out = append(out, p)
	}
	return out, nil
}

type reportRow struct {
	reportCoverage
	NodeID            string `json:"nodeId,omitempty"`
	sources           map[string]bool
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Requests          int64   `json:"requests"`
	Errors4xx         int64   `json:"errors4xx"`
	Errors5xx         int64   `json:"errors5xx"`
	Bytes             int64   `json:"bytes"`
	AvgLatencyMS      float64 `json:"avgLatencyMs"`
	CPUPercent        float64 `json:"cpuPercent"`
	MemoryPercent     float64 `json:"memoryPercent"`
	Connections       int64   `json:"connections"`
	RequestsPerSecond float64 `json:"requestsPerSecond"`
	SampleCount       int64   `json:"sampleCount"`
	latencyCount      int64
}

func (s *Server) reports(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, e := reportRange(r)
	if e != nil {
		return nil, e
	}
	group := r.URL.Query().Get("group")
	if group == "" {
		group = "node"
	}
	policy, err := retention(s.db)
	if err != nil {
		return nil, err
	}
	window := min(d, time.Duration(policy.Days)*24*time.Hour)
	now := time.Now()
	if group == "host" {
		return s.hostReports(r.Context(), d, window, now)
	}
	byService := group == "service" || group == "topology"
	if group != "node" && group != "machine" && !byService {
		return nil, problem(400, "分组无效")
	}
	nodes, e := list[Node](s.db, "node")
	if e != nil {
		return nil, e
	}
	sites, e := list[protocol.Site](s.db, "site")
	if e != nil {
		return nil, e
	}
	names := map[string]string{}
	for _, site := range sites {
		names[site.ID] = site.Name
	}
	workers := map[string]Node{}
	type reportKey struct{ id, node string }
	out := map[reportKey]*reportRow{}
	get := func(id, name, node string) *reportRow {
		key := reportKey{id, node}
		v := out[key]
		if v == nil {
			if name == "" {
				name = id
			}
			v = &reportRow{ID: id, Name: name, NodeID: node, sources: map[string]bool{}}
			out[key] = v
		}
		return v
	}
	for _, n := range nodes {
		workers[n.ID] = n
		if group == "node" {
			get(n.ID, n.Name, "").sources[n.ID] = true
		} else if group == "machine" {
			get(machineID(n), machineID(n), "").sources[n.ID] = true
		}
	}
	serviceRow := func(id, node string) *reportRow {
		if group == "service" {
			node = ""
		}
		return get(id, names[id], node)
	}
	if byService {
		for _, site := range sites {
			if group == "service" && len(site.NodeIDs) == 0 {
				serviceRow(site.ID, "")
			}
			for _, nid := range site.NodeIDs {
				serviceRow(site.ID, nid).sources[nid] = true
			}
		}
	}
	spans := sampleSpans{}
	e = s.scanSamples(r.Context(), now.Add(-window).UnixMilli(), now.UnixMilli(), "", func(node string, ms int64, b []byte) error {
		var m struct {
			LogSkippedBytes int64                  `json:"logSkippedBytes"`
			LogPendingBytes int64                  `json:"logPendingBytes"`
			CPUPercent      float64                `json:"cpuPercent"`
			MemoryPercent   float64                `json:"memoryPercent"`
			Connections     int64                  `json:"connections"`
			Requests        int64                  `json:"requests"`
			Sites           []protocol.SiteMetrics `json:"sites"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		spans.record(node, ms, m.LogSkippedBytes, m.LogPendingBytes)
		var target *reportRow
		if !byService {
			n := workers[node]
			key, label := node, n.Name
			if group == "machine" {
				key, label = machineID(n), machineID(n)
			}
			target = get(key, label, "")
			target.sources[node] = true
			target.Requests += m.Requests
			target.CPUPercent += m.CPUPercent
			target.MemoryPercent += m.MemoryPercent
			target.Connections += m.Connections
			target.SampleCount++
		}
		for _, sm := range m.Sites {
			row := target
			if byService {
				row = serviceRow(sm.SiteID, node)
				row.sources[node] = true
				row.Requests += sm.Requests
				row.SampleCount++
			}
			row.Errors4xx += sm.Errors4xx
			row.Errors5xx += sm.Errors5xx
			row.Bytes += sm.Bytes
			row.AvgLatencyMS += sm.SumLatencyMS
			row.latencyCount += sm.Requests
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	res := make([]reportRow, 0, len(out))
	for _, row := range out {
		if row.SampleCount > 0 {
			row.CPUPercent /= float64(row.SampleCount)
			row.MemoryPercent /= float64(row.SampleCount)
			row.Connections /= row.SampleCount
		}
		if row.latencyCount > 0 {
			row.AvgLatencyMS /= float64(row.latencyCount)
		}
		row.reportCoverage = spans.coverage(row.sources, now.UnixMilli(), d, window)
		row.RequestsPerSecond = float64(row.Requests) / window.Seconds()
		res = append(res, *row)
	}
	slices.SortFunc(res, func(a, b reportRow) int {
		if a.Requests > b.Requests {
			return -1
		}
		if a.Requests < b.Requests {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	return res, nil
}
func history(db *sql.DB, table string) ([]json.RawMessage, error) {
	switch table {
	case "notices", "deliveries":
	default:
		return nil, fmt.Errorf("unknown history")
	}
	rows, err := db.Query("SELECT body FROM " + table + " ORDER BY id DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if e := rows.Scan(&item); e != nil {
			return nil, e
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func waitUntil(ctx context.Context, interval time.Duration, fn func() (bool, error)) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		done, e := fn()
		if e != nil {
			return e
		}
		if done {
			return nil
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
