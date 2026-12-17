package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const tailBytes int64 = 512 << 10

func (r *Runtime) logPath(kind string) string {
	if r.state.LogsDir != "" {
		return filepath.Join(r.state.LogsDir, kind+".log")
	}
	return filepath.Join(r.Dir, "logs", kind+".log")
}
func (r *Runtime) note(level, message string) {
	f, err := os.OpenFile(r.logPath("worker"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	if len(message) > 2048 {
		message = message[:2048]
	}
	_ = json.NewEncoder(f).Encode(protocol.LogEntry{Time: time.Now().UTC(), Kind: "worker", Level: level, Message: message, Revision: r.state.Revision})
}
func decodeLine(kind string, line []byte) (protocol.LogEntry, bool) {
	var record struct {
		protocol.LogEntry
		Seconds float64 `json:"seconds"`
	}
	if kind != "error" {
		if json.Unmarshal(line, &record) != nil {
			return protocol.LogEntry{}, false
		}
		record.Kind = kind
		record.DurationMS = record.Seconds * 1000
		record.BlockedBy = blockedRuleID(record.Status, record.BlockedBy)
		if len(record.Path) > 2048 {
			record.Path = record.Path[:2048]
		}
		if len(record.Message) > 2048 {
			record.Message = record.Message[:2048]
		}
		for key, value := range record.Headers {
			switch key {
			case "User-Agent", "Referer", "Origin", "Content-Type", "CF-Connecting-IP", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto":
				if value == "" || value == "-" {
					delete(record.Headers, key)
				} else if len(value) > 512 {
					record.Headers[key] = value[:512]
				}
			default:
				delete(record.Headers, key)
			}
		}
		return record.LogEntry, true
	}
	if len(line) < 22 {
		return protocol.LogEntry{}, false
	}
	t, err := time.ParseInLocation("2006/01/02 15:04:05", string(line[:19]), time.Local)
	if err != nil {
		return protocol.LogEntry{}, false
	}
	level, _, _ := strings.Cut(strings.TrimPrefix(string(line[20:]), "["), "]")
	if len(line) > 2048 {
		line = line[:2048]
	}
	record.LogEntry = protocol.LogEntry{Time: t.UTC(), Kind: "error", Level: level, Message: string(line)}
	// Nginx includes these fields on request-scoped errors. Process-wide errors
	// have no virtual host and retain an empty site and request context.
	field := func(name string) string {
		_, v, ok := strings.Cut(string(line), ", "+name+": ")
		if !ok {
			return ""
		}
		v, _, _ = strings.Cut(v, ", ")
		return strings.Trim(strings.TrimSpace(v), "\"")
	}
	record.Client = field("client")
	record.Host = field("server")
	record.Authority = field("host")
	if host := protocol.NormalizeHost(record.Authority); host != "" {
		record.Host = host
	}
	record.RequestID = field("request_id")
	record.Upstream = field("upstream")
	if request := strings.Fields(field("request")); len(request) >= 2 {
		record.Method = request[0]
		record.Path, _, _ = strings.Cut(request[1], "?")
	}
	return record.LogEntry, true
}
func blockedRuleID(status int, value string) string {
	id, ok := strings.CutPrefix(value, "r_")
	if status == 403 && ok && identifier.MatchString(id) {
		return id
	}
	return ""
}
func tailLines(path string, kind string, visit func(protocol.LogEntry)) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	off := max(int64(0), info.Size()-tailBytes)
	buf, err := io.ReadAll(io.NewSectionReader(f, off, info.Size()-off))
	if err != nil {
		return err
	}
	if off > 0 {
		_, buf, _ = bytes.Cut(buf, []byte{'\n'})
	}
	for line := range bytes.SplitSeq(buf, []byte{'\n'}) {
		if len(line) > 0 {
			if e, ok := decodeLine(kind, line); ok {
				visit(e)
			}
		}
	}
	return nil
}
func (r *Runtime) query(q protocol.LogQuery) protocol.LogResult {
	if q.Page {
		return r.pageLogs(q)
	}
	if q.Traffic {
		detail, err := r.trafficDetail(q)
		result := protocol.LogResult{ID: q.ID, Traffic: detail}
		if err != nil {
			result.Error = err.Error()
		}
		return result
	}
	if q.Follow {
		return r.followLogs(q)
	}
	result := protocol.LogResult{ID: q.ID, Entries: []protocol.LogEntry{}}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	match := r.logFilter(q)
	for _, kind := range []string{"access", "error", "worker"} {
		if q.Kind != "" && q.Kind != kind {
			continue
		}
		var entries []protocol.LogEntry
		for _, suffix := range []string{".1", ""} {
			err := tailLines(r.logPath(kind)+suffix, kind, func(e protocol.LogEntry) {
				if match(&e) {
					entries = append(entries, e)
				}
			})
			if err != nil {
				result.Error = err.Error()
			}
		}
		if len(entries) > limit {
			entries = entries[len(entries)-limit:]
		}
		result.Entries = append(result.Entries, entries...)
	}
	sort.SliceStable(result.Entries, func(i, j int) bool { return result.Entries[i].Time.Before(result.Entries[j].Time) })
	if len(result.Entries) > limit {
		result.Entries = result.Entries[len(result.Entries)-limit:]
	}
	size := 0
	for i := len(result.Entries) - 1; i >= 0; i-- {
		row, _ := json.Marshal(result.Entries[i])
		size += len(row) + 1
		if size > followPayloadLimit {
			result.Entries = result.Entries[i+1:]
			break
		}
	}
	return result
}

func (r *Runtime) logFilter(q protocol.LogQuery) func(*protocol.LogEntry) bool {
	needle := strings.ToLower(q.Search)
	client, _ := netip.ParsePrefix(q.Client)
	clientIP, _ := netip.ParseAddr(q.Client)
	var host, path string
	if value, ok := strings.CutPrefix(q.Search, `"host":`); ok {
		if json.Unmarshal([]byte(value), &host) == nil {
			host = protocol.NormalizeHost(host)
		}
	}
	if value, ok := strings.CutPrefix(q.Search, `"path":`); ok {
		_ = json.Unmarshal([]byte(value), &path)
	}
	return func(e *protocol.LogEntry) bool {
		if e.Kind == "error" && !e.Time.Before(r.state.ActiveSince) {
			host := strings.ToLower(e.Host)
			e.SiteID = logErrorSite(r.state.DomainSites, host)
			e.Revision = r.state.Revision
		}
		if e.Time.Before(q.Since) || !q.Until.IsZero() && !e.Time.Before(q.Until) || (q.SiteID != "" && e.SiteID != q.SiteID) || (q.Status != 0 && q.Status != e.Status) {
			return false
		}
		if len(q.StatusClasses) > 0 && !slices.Contains(q.StatusClasses, e.Status/100) ||
			len(q.Methods) > 0 && !slices.Contains(q.Methods, e.Method) ||
			q.PathPrefix != "" && !strings.HasPrefix(e.Path, q.PathPrefix) ||
			q.RequestID != "" && e.RequestID != q.RequestID ||
			q.UpstreamID != "" && e.UpstreamID != q.UpstreamID ||
			q.Upstream != "" && !slices.Contains(strings.FieldsFunc(e.Upstream, func(r rune) bool { return r == ',' || r == ' ' }), q.Upstream) ||
			q.MinDurationMS > 0 && e.DurationMS < q.MinDurationMS ||
			q.Blocked && e.BlockedBy == "" {
			return false
		}
		if len(q.Hosts) > 0 && !BlacklistCovers(q.Hosts, protocol.NormalizeHost(e.Host)) {
			return false
		}
		if q.Client != "" {
			ip, _ := netip.ParseAddr(e.Client)
			if !ip.IsValid() || ip.Unmap() != clientIP.Unmap() && !client.Contains(ip.Unmap()) {
				return false
			}
		}
		switch q.Preset {
		case "errors":
			if e.Status < 400 || e.Status >= 600 {
				return false
			}
		case "5xx":
			if e.Status/100 != 5 {
				return false
			}
		case "slow":
			if e.DurationMS < 1000 {
				return false
			}
		}
		if host != "" {
			return protocol.NormalizeHost(e.Host) == host
		}
		if path != "" {
			return e.Path == path
		}
		if needle == "" {
			return true
		}
		if strings.HasPrefix(needle, "*.") && validDomain(needle) {
			return strings.HasSuffix(strings.ToLower(e.Host), needle[1:])
		}
		b, _ := json.Marshal(e)
		return strings.Contains(strings.ToLower(string(b)), needle)
	}
}

func logErrorSite(sites map[string]string, host string) string {
	if site, exists := sites[host]; exists {
		return site
	}
	for i := strings.IndexByte(host, '.'); i >= 0; {
		if site, exists := sites["*"+host[i:]]; exists {
			return site
		}
		next := strings.IndexByte(host[i+1:], '.')
		if next < 0 {
			return ""
		}
		i += next + 1
	}
	return ""
}

// Segment 0 is the live log. Higher suffixes are older rotations.
type logSegment struct {
	path   string
	number int
}

func logSegments(base string) ([]logSegment, error) {
	dir, name := filepath.Dir(base), filepath.Base(base)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var result []logSegment
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		n := 0
		if entry.Name() != name {
			suffix, ok := strings.CutPrefix(entry.Name(), name+".")
			if !ok {
				continue
			}
			n, err = strconv.Atoi(suffix)
			if err != nil || n < 1 || strconv.Itoa(n) != suffix {
				continue
			}
		}
		result = append(result, logSegment{filepath.Join(dir, entry.Name()), n})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].number > result[j].number })
	return result, nil
}

func (r *Runtime) rotate() (err error) {
	policy := r.state.LogPolicy
	size := policy.MaxMegabytes
	if size <= 0 {
		size = 10
	}
	size = min(size, 4096)
	keep := policy.KeepFiles
	if keep <= 0 {
		keep = 3
	}
	keep = min(keep, 100)
	reopen := false
	defer func() {
		// An unrelated rotation error must not strand Nginx writing to a renamed file.
		if reopen {
			if _, ok := r.actual(); ok {
				err = errors.Join(err, r.invoke("entry.conf", "-s", "reopen"))
			}
		}
	}()
	for _, kind := range []string{"access", "error", "worker", "startup", "private-access"} {
		base := r.logPath(kind)
		nginxLog := kind == "access" || kind == "error" || kind == "private-access"
		segments, e := logSegments(base)
		if e != nil {
			return e
		}
		current, e := os.Stat(base)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		rotateCurrent := e == nil && current.Size() >= int64(size)<<20
		if current == nil && nginxLog && (kind != "access" || policy.Enabled) {
			// Retry reopen if a previous signal failed after renaming the file.
			if _, e := os.Stat(base + ".1"); e == nil {
				reopen = true
			}
		}
		for _, seg := range segments {
			if seg.number < keep || seg.number == keep && !rotateCurrent {
				continue
			}
			// Statistics are best effort. Retention also applies to unread segments.
			if e := os.Remove(seg.path); e != nil {
				return e
			}
		}
		if !rotateCurrent {
			continue
		}
		for _, seg := range segments {
			if seg.number >= keep {
				continue
			}
			if e := os.Rename(seg.path, fmt.Sprintf("%s.%d", base, seg.number+1)); e != nil {
				return e
			}
			if seg.number == 0 && nginxLog {
				reopen = true
			}
		}
	}
	return nil
}

const sampleReadBudget int64 = 4 << 20

type fileCursor struct {
	PendingBytes int64 `json:"pendingBytes,omitempty"`
	PendingSince int64 `json:"pendingSince,omitempty"`
	Offset       int64 `json:"offset"`
	Skipping     bool  `json:"skipping,omitempty"`
}
type sampler struct {
	autoBan                          map[autoBanKey]autoBanWindow
	catchUp                          bool
	previousRequests, previousProbes int64
	hasRequests                      bool
	busy, total                      uint64
	cursors                          map[string]fileCursor
}

func newSampler(r *Runtime) (*sampler, error) {
	s := &sampler{cursors: map[string]fileCursor{}}
	// On the first run after upgrading, all existing logs were handled by the
	// previous agent. From this baseline on, resume from the durable checkpoint.
	segments, err := logSegments(r.logPath("access"))
	if err != nil {
		return nil, err
	}
	for _, seg := range segments {
		f, err := os.Open(seg.path)
		if err != nil {
			return nil, err
		}
		id, size, err := fileIdentity(f)
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		s.cursors[id] = fileCursor{Offset: size}
	}
	return s, nil
}
func (s *sampler) collect(r *Runtime) (*protocol.Metrics, error) {
	m := &protocol.Metrics{Time: time.Now().UTC()}
	busy, total, used, mem := hostSample()
	if s.total > 0 && total > s.total && busy >= s.busy {
		m.CPUPercent = float64(busy-s.busy) * 100 / float64(total-s.total)
	}
	s.busy = busy
	s.total = total
	if mem > 0 {
		m.MemoryPercent = float64(used) * 100 / float64(mem)
	}
	if r.stub {
		if status, err := r.get("status"); err == nil {
			lines := strings.Split(status, "\n")
			if len(lines) >= 3 {
				fmt.Sscanf(lines[0], "Active connections: %d", &m.Connections)
				f := strings.Fields(lines[2])
				if len(f) == 3 {
					count, parseErr := strconv.ParseInt(f[2], 10, 64)
					if parseErr == nil {
						var probes int64
						if r.probeRequests != nil {
							probes = r.probeRequests.Load()
						}
						if s.hasRequests && count >= s.previousRequests {
							m.Requests = max(int64(0), count-s.previousRequests-(probes-s.previousProbes))
						}
						s.previousRequests = count
						s.previousProbes = probes
						s.hasRequests = true
						m.Connections = max(int64(0), m.Connections-1)
					}
				}
			}
		}
	}
	segments, err := logSegments(r.logPath("access"))
	if err != nil {
		return nil, err
	}
	stats := map[string]*protocol.SiteMetrics{}
	hosts := map[protocol.HostKey]protocol.HostMetrics{}
	hits := map[string]int64{}
	counter := s.autoBanCounter(r, m)
	// Limit both work per pass and backlog. Prefer the newest segments and
	// discard only statistics, never the underlying log. Keep at most two
	// additional passes queued even when input outpaces sampling.
	slices.Reverse(segments)
	budget, keep := sampleReadBudget, 3*sampleReadBudget
	s.catchUp = false
	positions := map[string]fileCursor{}
	for _, seg := range segments {
		f, err := os.Open(seg.path)
		if err != nil {
			return nil, err
		}
		id, size, err := fileIdentity(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if _, seen := positions[id]; seen {
			f.Close()
			continue
		}
		pos := s.cursors[id]
		if pos.Offset > size {
			m.LogSkippedBytes += pos.PendingBytes
			pos = fileCursor{}
		}
		if discard := size - pos.Offset - keep; discard > 0 {
			m.LogSkippedBytes += discard
			pos, err = followStart(f, size-keep)
			if err != nil {
				f.Close()
				return nil, err
			}
		}
		keep -= size - pos.Offset
		previousEnd := pos.Offset + pos.PendingBytes
		since := pos.PendingSince
		if since != 0 {
			m.LogLagSeconds = max(m.LogLagSeconds, m.Time.Unix()-since)
		}
		if budget > 0 && size > pos.Offset {
			n := min(size-pos.Offset, budget)
			err = countLogLines(io.NewSectionReader(f, pos.Offset, n), &pos, stats, hosts, hits, counter)
			budget -= n
		}
		f.Close()
		if err != nil {
			return nil, err
		}
		pos.PendingBytes = size - pos.Offset
		pos.PendingSince = 0
		if pos.PendingBytes > 0 && budget == 0 {
			if since == 0 || pos.Offset >= previousEnd {
				since = m.Time.Unix()
			}
			pos.PendingSince = since
			m.LogPendingBytes += pos.PendingBytes
		}
		positions[id] = pos
	}
	for id, old := range s.cursors {
		if _, exists := positions[id]; !exists {
			m.LogSkippedBytes += old.PendingBytes
		}
	}
	// Also schedule an early pass before a steady busy stream builds up.
	s.catchUp = budget < sampleReadBudget/2
	s.cursors = positions
	var loggedRequests int64
	for _, v := range stats {
		m.Sites = append(m.Sites, *v)
		loggedRequests += v.Requests
	}
	for _, v := range hosts {
		m.Hosts = append(m.Hosts, v)
	}
	if len(hits) > 0 {
		m.BlocklistHits = hits
	}
	if r.state.LogPolicy.Enabled || !r.stub {
		// Keep node and service counters on the same completed requests. A
		// stub_status baseline can miss traffic before the first sample or restart.
		m.Requests = loggedRequests
	}
	return m, nil
}

type logTotals struct {
	SiteID    string  `json:"siteId"`
	Host      string  `json:"host"`
	Authority *string `json:"authority"`
	Status    int     `json:"status"`
	BlockedBy string  `json:"blockedBy"`
	Seconds   float64 `json:"seconds"`
	Bytes     int64   `json:"bytes"`
}

func countLogLines(r io.Reader, pos *fileCursor, stats map[string]*protocol.SiteMetrics, hosts map[protocol.HostKey]protocol.HostMetrics, hits map[string]int64, counter *autoBanCounter) error {
	return readLogLines(r, pos, func(line []byte) bool {
		var entry logTotals
		var err error
		if counter == nil {
			err = json.Unmarshal(line, &entry)
		} else {
			// Decode the extra fields in the same pass, only when monitoring.
			var event struct {
				logTotals
				banEvent
			}
			err = json.Unmarshal(line, &event)
			entry = event.logTotals
			if err == nil && entry.SiteID != "" && entry.BlockedBy == "" && (entry.Status/100 == 4 || counter.sensitive) {
				counter.observe(entry.SiteID, entry.Host, entry.Status, event.banEvent)
			}
		}
		if err != nil || entry.SiteID == "" {
			return true
		}
		if id := blockedRuleID(entry.Status, entry.BlockedBy); id != "" {
			if _, seen := hits[id]; seen || len(hits) < protocol.MaxHostMetrics {
				hits[id]++
			}
		}
		v := stats[entry.SiteID]
		if v == nil {
			if len(stats) >= 4096 {
				return true
			}
			v = &protocol.SiteMetrics{SiteID: entry.SiteID}
			stats[entry.SiteID] = v
		}
		v.Requests++
		v.Bytes += entry.Bytes
		v.SumLatencyMS += entry.Seconds * 1000
		switch entry.Status / 100 {
		case 4:
			v.Errors4xx++
		case 5:
			v.Errors5xx++
		}
		observed := entry.Host
		if entry.Authority != nil {
			observed = *entry.Authority
		}
		host := protocol.NormalizeHost(observed)
		if host != "" {
			key := protocol.HostKey{SiteID: entry.SiteID, Host: host}
			row, exists := hosts[key]
			if exists || len(hosts) < protocol.MaxHostMetrics {
				row.SiteID, row.Host = key.SiteID, key.Host
				row.Requests++
				switch entry.Status / 100 {
				case 4:
					row.Errors4xx++
				case 5:
					row.Errors5xx++
				}
				hosts[key] = row
			}
		}
		return true
	})
}

// Advances over whole lines, retaining a final partial line for the next read.
// Oversized lines are skipped without pinning the cursor at their start.
func readLogLines(r io.Reader, pos *fileCursor, visit func([]byte) bool) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			pos.Offset += int64(len(line))
			pos.Skipping = true
			continue
		}
		if errors.Is(err, io.EOF) {
			// Incomplete normal rows are read again once their newline arrives.
			if pos.Skipping {
				pos.Offset += int64(len(line))
			}
			return nil
		}
		if err != nil {
			return err
		}
		pos.Offset += int64(len(line))
		if pos.Skipping {
			pos.Skipping = false
			continue
		}
		if !visit(line[:len(line)-1]) {
			return nil
		}
	}
}
