package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const tailBytes int64 = 512 << 10

func (r *Runtime) logPath(kind string) string { return filepath.Join(r.Dir, "logs", kind+".log") }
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
		if len(record.Path) > 2048 {
			record.Path = record.Path[:2048]
		}
		if len(record.Message) > 2048 {
			record.Message = record.Message[:2048]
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
	record.LogEntry = protocol.LogEntry{Time: t, Kind: "error", Level: level, Message: string(line)}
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
	record.Upstream = field("upstream")
	if request := strings.Fields(field("request")); len(request) >= 2 {
		record.Method = request[0]
		record.Path, _, _ = strings.Cut(request[1], "?")
	}
	return record.LogEntry, true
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
	result := protocol.LogResult{ID: q.ID, Entries: []protocol.LogEntry{}}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	needle := strings.ToLower(q.Search)
	for _, kind := range []string{"access", "error", "worker"} {
		if q.Kind != "" && q.Kind != kind {
			continue
		}
		var entries []protocol.LogEntry
		for _, suffix := range []string{".1", ""} {
			err := tailLines(r.logPath(kind)+suffix, kind, func(e protocol.LogEntry) {
				if kind == "error" && !e.Time.Before(r.state.ActiveSince) {
					e.SiteID = r.state.DomainSites[strings.ToLower(e.Host)]
					e.Revision = r.state.Revision
				}
				if e.Time.Before(q.Since) || (q.SiteID != "" && e.SiteID != q.SiteID) || (q.Status != 0 && q.Status != e.Status) {
					return
				}
				if needle != "" {
					b, _ := json.Marshal(e)
					if !strings.Contains(strings.ToLower(string(b)), needle) {
						return
					}
				}
				entries = append(entries, e)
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
	return result
}
func (r *Runtime) rotate() error {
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
	var reopen bool
	for _, kind := range []string{"access", "error", "worker", "startup"} {
		path := r.logPath(kind)
		st, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if st.Size() < int64(size)<<20 {
			continue
		}
		for i := keep; i > 1; i-- {
			if err := os.Rename(fmt.Sprintf("%s.%d", path, i-1), fmt.Sprintf("%s.%d", path, i)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
		if kind == "access" || kind == "error" {
			reopen = true
		}
	}
	if reopen {
		if _, ok := r.actual(); ok {
			return r.invoke("entry.conf", "-s", "reopen")
		}
	}
	return nil
}

type sampler struct {
	previousRequests, previousProbes int64
	hasRequests                      bool
	busy, total                      uint64
	info                             os.FileInfo
	offset                           int64
}

func newSampler(r *Runtime) *sampler {
	s := &sampler{}
	// Skip traffic from before this agent session. A log first created by a
	// future deployment starts at offset zero, so its first requests count.
	if info, err := os.Stat(r.logPath("access")); err == nil {
		s.info = info
		s.offset = info.Size()
	}
	return s
}

func (s *sampler) collect(r *Runtime) *protocol.Metrics {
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
						if s.hasRequests && count >= s.previousRequests {
							// The private revision/status checks are also counted by stub_status.
							m.Requests = max(int64(0), count-s.previousRequests-(r.probeRequests-s.previousProbes))
						}
						s.previousRequests = count
						s.previousProbes = r.probeRequests
						s.hasRequests = true
						m.Connections = max(int64(0), m.Connections-1)
					}
				}
			}
		}
	}
	f, err := os.Open(r.logPath("access"))
	if err != nil {
		return m
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return m
	}
	if s.info == nil || !os.SameFile(s.info, info) || info.Size() < s.offset {
		s.offset = 0
	}
	s.info = info
	// Recent-log queries are bounded tails, but metrics must count every new
	// request. Stream a bounded batch from the cursor and pick up any backlog
	// on the next heartbeat. Incomplete and oversized rows never grow memory.
	end := min(info.Size(), s.offset+(32<<20))
	reader := bufio.NewReaderSize(io.NewSectionReader(f, s.offset, end-s.offset), 64<<10)
	var consumed int64
	oversized := false
	stats := map[string]*protocol.SiteMetrics{}
	for {
		line, e := reader.ReadSlice('\n')
		consumed += int64(len(line))
		if errors.Is(e, bufio.ErrBufferFull) {
			oversized = true
			continue
		}
		if e != nil {
			// A record longer than the entire batch cannot be a valid Nginx log
			// entry. Move past this fragment to keep subsequent batches flowing.
			if oversized && end < info.Size() {
				s.offset += consumed
			}
			break
		}
		s.offset += consumed
		consumed = 0
		if oversized {
			oversized = false
			continue
		}
		entry, ok := decodeLine("access", line)
		if !ok || entry.SiteID == "" {
			continue
		}
		v := stats[entry.SiteID]
		if v == nil {
			v = &protocol.SiteMetrics{SiteID: entry.SiteID}
			stats[entry.SiteID] = v
		}
		v.Requests++
		v.Bytes += entry.Bytes
		v.SumLatencyMS += entry.DurationMS
		switch entry.Status / 100 {
		case 4:
			v.Errors4xx++
		case 5:
			v.Errors5xx++
		}
	}
	var loggedRequests int64
	for _, v := range stats {
		m.Sites = append(m.Sites, *v)
		loggedRequests += v.Requests
	}
	if r.state.LogPolicy.Enabled || !r.stub {
		// Keep node and service counters on the same completed requests. A
		// stub_status baseline can miss traffic before the first sample or restart.
		m.Requests = loggedRequests
	}
	return m
}
