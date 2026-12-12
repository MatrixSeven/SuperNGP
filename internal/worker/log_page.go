package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const (
	logPageBlock     = 64 << 10
	logPageReadLimit = 8 << 20
	logPageFiles     = 101 // Active file and the maximum configurable retention.
)

type logPageFile struct {
	ID   string `json:"id"`
	End  int64  `json:"end"`
	Skip bool   `json:"skip,omitempty"` // The cursor is inside an oversized or incomplete line.
}

type logPageCursor struct {
	Query string        `json:"query"`
	Files []logPageFile `json:"files"`
}

type logPageRead struct {
	done   context.Context
	result protocol.LogResult
}

func startLogPageRead(read func() protocol.LogResult) *logPageRead {
	done, finish := context.WithCancel(context.Background())
	page := &logPageRead{done: done}
	go func() {
		defer finish()
		page.result = read()
	}()
	return page
}

// Interrupt a waiting long poll when a page is ready to be acknowledged.
// A slow local read leaves the normal heartbeat and publish loop running.
func (p *logPageRead) syncContext(ctx context.Context) (context.Context, func()) {
	poll, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.done, cancel)
	return poll, func() { stop(); cancel() }
}

func (r *Runtime) pageLogs(q protocol.LogQuery) protocol.LogResult {
	result := protocol.LogResult{ID: q.ID, Entries: []protocol.LogEntry{}}
	if err := r.readLogPage(q, &result); err != nil {
		return protocol.LogResult{ID: q.ID, Error: err.Error()}
	}
	return result
}

func logPageKey(instance string, query protocol.LogQuery) string {
	query.ID, query.Cursor, query.Limit = "", "", 0
	payload, _ := json.Marshal(query)
	hash := sha256.Sum256(append(payload, instance...))
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func encodeLogPage(cursor logPageCursor) (string, error) {
	data, err := json.Marshal(cursor)
	if err != nil || base64.RawURLEncoding.EncodedLen(len(data)) > protocol.MaxLogCursor {
		return "", errors.New("日志轮转文件过多，无法记录分页位置")
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func (r *Runtime) readLogPage(q protocol.LogQuery, result *protocol.LogResult) error {
	switch q.Kind {
	case "access", "error", "worker":
	default:
		return errors.New("未知日志类型")
	}
	key := logPageKey(r.state.Instance, q)
	cursor := logPageCursor{Query: key}
	if q.Cursor != "" {
		if len(q.Cursor) > protocol.MaxLogCursor {
			return errors.New("日志分页位置无效，请重新查询")
		}
		data, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.Query != key || len(cursor.Files) > logPageFiles {
			return errors.New("日志分页位置与查询条件不符，请重新查询")
		}
	}
	segments, err := logSegments(r.logPath(q.Kind))
	if err != nil {
		return err
	}
	slices.Reverse(segments)
	if len(segments) > logPageFiles {
		segments = segments[:logPageFiles]
		result.Gap = true
	}
	paths := make(map[string]string, len(segments))
	for _, segment := range segments {
		// Continuations look through the rotations, even for the current-file
		// scope: a file keeps its identity as it moves to .1, .2, and so on.
		if q.Cursor == "" && q.CurrentFile && segment.number != 0 {
			break
		}
		f, err := os.Open(segment.path)
		if errors.Is(err, os.ErrNotExist) {
			result.Gap = true
			continue
		}
		if err != nil {
			return err
		}
		id, size, err := fileIdentity(f)
		f.Close()
		if err != nil {
			return err
		}
		if _, seen := paths[id]; seen {
			continue
		}
		paths[id] = segment.path
		if q.Cursor == "" && size > 0 {
			cursor.Files = append(cursor.Files, logPageFile{ID: id, End: size})
		}
	}
	remaining, payload := int64(logPageReadLimit), 0
	if q.Cursor == "" {
		result.PageStart, err = encodeLogPage(cursor)
		if err != nil {
			return err
		}
	}
	limit := min(protocol.MaxLogPageEntries, q.Limit)
	if limit < 1 {
		limit = protocol.MaxLogPageEntries
	}
	// Reject non-matches before decoding headers and other JSON fields.
	var status, needle []byte
	if q.Kind == "access" {
		if q.Status != 0 {
			status = []byte(strconv.Itoa(q.Status))
		} else if q.Preset == "5xx" {
			status = []byte("5")
		}
		if q.Search != "" && !strings.HasPrefix(q.Search, "*.") &&
			!strings.HasPrefix(q.Search, `"host":`) && !strings.HasPrefix(q.Search, `"path":`) {
			needle = []byte(strings.ToLower(q.Search))
			q.Search = ""
		}
	}
	match := r.logFilter(q)
	if q.ScanStats {
		result.Stats = &protocol.LogStats{}
	}
	var oldest time.Time
	visit := func(line []byte) (consumed, more bool) {
		skip := false
		if len(status) > 0 {
			_, value, ok := bytes.Cut(line, []byte(`"status":`))
			skip = ok && !bytes.HasPrefix(bytes.TrimLeft(value, " \t"), status)
		}
		if !skip && len(needle) > 0 {
			skip = !bytes.Contains(bytes.ToLower(line), needle)
		}
		var entry protocol.LogEntry
		// The Nginx log format starts with time. Keep the scan boundary
		// even if this entire batch has no hits.
		if skip && bytes.HasPrefix(line, []byte(`{"time":"`)) {
			stamp, _, _ := bytes.Cut(line[len(`{"time":"`):], []byte{'"'})
			entry.Time, _ = time.Parse(time.RFC3339, string(stamp))
			if entry.Time.IsZero() {
				return true, true
			}
		} else {
			var ok bool
			if entry, ok = decodeLine(q.Kind, line); !ok {
				return true, true
			}
		}
		if oldest.IsZero() || entry.Time.Before(oldest) {
			oldest = entry.Time
		}
		if result.Stats != nil && !entry.Time.Before(q.Since) && (q.Until.IsZero() || entry.Time.Before(q.Until)) {
			result.Stats.ObserveTime(entry.Time)
		}
		if skip || !match(&entry) {
			return true, true
		}
		if result.Stats != nil {
			result.Stats.Observe(entry)
			return true, true
		}
		data, err := json.Marshal(entry)
		if err != nil || len(data)+1 > followPayloadLimit {
			return true, true
		}
		if payload+len(data)+1 > followPayloadLimit {
			return false, false
		}
		payload += len(data) + 1
		result.Entries = append(result.Entries, entry)
		return true, len(result.Entries) < limit
	}
	buffer := make([]byte, logPageBlock)
	for len(cursor.Files) > 0 && remaining > 0 && len(result.Entries) < limit {
		position := &cursor.Files[0]
		if position.End <= 0 || paths[position.ID] == "" {
			result.Gap = true
			cursor.Files = cursor.Files[1:]
			continue
		}
		f, err := os.Open(paths[position.ID])
		if errors.Is(err, os.ErrNotExist) {
			result.Gap = true
			cursor.Files = cursor.Files[1:]
			continue
		}
		if err != nil {
			return err
		}
		id, size, err := fileIdentity(f)
		if err == nil && id == position.ID && size >= position.End {
			err = scanLogPageFile(f, position, buffer, &remaining, visit)
			if errors.Is(err, io.EOF) {
				err = nil // The file was truncated between the identity check and read.
				result.Gap = true
				position.End = 0
			}
		} else if err == nil {
			result.Gap = true
			position.End = 0
		}
		f.Close()
		if err != nil {
			return err
		}
		if position.End > 0 {
			break
		}
		cursor.Files = cursor.Files[1:]
	}
	if !oldest.IsZero() {
		result.ScannedUntil = &oldest
	}
	result.More = len(cursor.Files) > 0
	result.ScannedBytes = int64(logPageReadLimit) - remaining
	result.ScanLimited = result.More && remaining == 0 && len(result.Entries) < limit
	if result.Stats != nil {
		result.Stats.ScannedBytes = result.ScannedBytes
		result.Stats.Partial = result.Gap || result.More && (q.Since.IsZero() ||
			result.ScannedUntil == nil || !result.ScannedUntil.Before(q.Since))
	}
	if result.More {
		result.Cursor, err = encodeLogPage(cursor)
	}
	return err
}

// Read backwards in blocks. End is the last unconsumed newline boundary;
// a normal line split by the read budget is left for the next request.
func scanLogPageFile(f *os.File, position *logPageFile, buffer []byte, remaining *int64, visit func([]byte) (bool, bool)) error {
	end := position.End
	drop, first := position.Skip, true
	var carry []byte
	for end > 0 && *remaining > 0 {
		n := min(int64(len(buffer)), end, *remaining)
		start := end - n
		chunk := buffer[:n]
		if _, err := f.ReadAt(chunk, start); err != nil {
			return err
		}
		*remaining -= n
		if first && !drop {
			if chunk[len(chunk)-1] == '\n' {
				chunk = chunk[:len(chunk)-1]
			} else {
				drop = true // Exclude a line still being written when queried.
			}
		}
		first = false
		for {
			boundary := bytes.LastIndexByte(chunk, '\n')
			fragment := chunk[boundary+1:]
			if len(fragment)+len(carry) >= logPageBlock {
				drop, carry = true, nil
			}
			if boundary < 0 && start > 0 {
				if !drop {
					carry = slices.Concat(fragment, carry)
				}
				break
			}
			next := start + int64(boundary+1)
			if !drop && len(fragment)+len(carry) > 0 {
				line := fragment
				if len(carry) > 0 {
					line = slices.Concat(fragment, carry)
				}
				consumed, more := visit(line)
				if consumed {
					position.End, position.Skip = next, false
				}
				if !more {
					return nil
				}
			}
			position.End, position.Skip = next, false
			drop, carry = false, nil
			if next == 0 {
				return nil
			}
			chunk = chunk[:boundary]
		}
		end = start
	}
	if drop {
		position.End, position.Skip = end, true
	}
	return nil
}
