package worker

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"super-ngp/internal/protocol"
)

const (
	followReadLimit    int64 = 2 << 20
	followPayloadLimit       = 512 << 10
)

type logFollowPosition struct {
	fileCursor
	Pending bool `json:"pending,omitempty"`
}

type logFollowCursor struct {
	Stream    string                       `json:"stream"`
	Anchor    string                       `json:"anchor,omitempty"`
	Positions map[string]logFollowPosition `json:"positions"`
}

func (r *Runtime) followLogs(q protocol.LogQuery) protocol.LogResult {
	result := protocol.LogResult{ID: q.ID, Entries: []protocol.LogEntry{}}
	cursor, err := r.readFollowPage(q, &result)
	if err != nil {
		return protocol.LogResult{ID: q.ID, Error: err.Error()}
	}
	data, err := json.Marshal(cursor)
	if err != nil || base64.RawURLEncoding.EncodedLen(len(data)) > protocol.MaxLogCursor {
		return protocol.LogResult{ID: q.ID, Error: "日志轮转文件过多，无法记录实时进度"}
	}
	if next := base64.RawURLEncoding.EncodeToString(data); next != q.Cursor {
		result.Cursor = next
	}
	return result
}

func (r *Runtime) readFollowPage(q protocol.LogQuery, result *protocol.LogResult) (logFollowCursor, error) {
	var previous logFollowCursor
	next := logFollowCursor{
		Stream:    r.state.Instance + "/" + q.Kind,
		Positions: map[string]logFollowPosition{},
	}
	switch q.Kind {
	case "access", "error", "worker":
	default:
		return next, errors.New("未知日志类型")
	}
	initial := q.Cursor == ""
	if !initial {
		if len(q.Cursor) > protocol.MaxLogCursor {
			return next, errors.New("日志游标无效")
		}
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(raw, &previous) != nil || previous.Stream != next.Stream || previous.Positions == nil {
			return next, errors.New("日志游标无效，请重新开启实时跟随")
		}
	}

	segments, err := logSegments(r.logPath(q.Kind))
	if err != nil {
		return next, err
	}
	match := r.logFilter(q)
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	remaining := followReadLimit
	payload := 0
	logSizes := make([]int, 0, limit)
	for _, segment := range segments {
		f, err := os.Open(segment.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return next, err
		}
		fileID, size, err := fileIdentity(f)
		if err != nil {
			f.Close()
			return next, err
		}
		if _, seen := next.Positions[fileID]; seen {
			f.Close()
			continue
		}
		next.Anchor = fileID
		pos := previous.Positions[fileID]
		if pos.Offset < 0 {
			f.Close()
			return next, errors.New("日志游标偏移无效")
		}
		if pos.Offset > size {
			pos = logFollowPosition{}
			result.Gap = true
		}
		if initial {
			// The first page uses the same recent history window as a manual
			// query. All retained files get a baseline for late writes to them.
			start := size
			if segment.number <= 1 {
				start = max(int64(0), size-tailBytes)
			}
			pos.fileCursor, err = followStart(f, start)
			if err != nil {
				f.Close()
				return next, err
			}
		}
		available := size - pos.Offset
		n := available
		if !initial {
			if len(result.Entries) >= limit || payload >= followPayloadLimit {
				n = 0
			}
			n = min(n, remaining)
			remaining -= n
		}
		stopped := false
		err = readLogLines(io.NewSectionReader(f, pos.Offset, n), &pos.fileCursor, func(line []byte) bool {
			e, ok := decodeLine(q.Kind, line)
			if !ok || !match(&e) {
				return true
			}
			raw, _ := json.Marshal(e)
			length := len(raw) + 1
			if !initial && len(result.Entries) > 0 && payload+length > followPayloadLimit {
				// This complete line belongs to the next page.
				pos.Offset -= int64(len(line) + 1)
				stopped = true
				return false
			}
			payload += length
			result.Entries = append(result.Entries, e)
			if initial {
				logSizes = append(logSizes, length)
				return true
			}
			stopped = len(result.Entries) >= limit
			return !stopped
		})
		f.Close()
		if err != nil {
			return next, err
		}
		pos.Pending = n < available || stopped && pos.Offset < size
		if pos.Pending {
			// Finish this file on the next page before reading newer segments.
			remaining = 0
		}
		result.More = result.More || pos.Pending
		next.Positions[fileID] = pos
	}
	if _, exists := next.Positions[previous.Anchor]; previous.Anchor != "" && !exists {
		result.Gap = true
	}
	for id, old := range previous.Positions {
		if _, exists := next.Positions[id]; old.Pending && !exists {
			result.Gap = true
		}
	}
	if initial {
		start := 0
		for len(result.Entries)-start > 1 && (len(result.Entries)-start > limit || payload > followPayloadLimit) {
			payload -= logSizes[start]
			start++
		}
		result.Entries = result.Entries[start:]
		sort.SliceStable(result.Entries, func(i, j int) bool { return result.Entries[i].Time.Before(result.Entries[j].Time) })
	}
	return next, nil
}

func followStart(f *os.File, offset int64) (fileCursor, error) {
	pos := fileCursor{Offset: offset}
	if offset > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], offset-1); err != nil {
			return pos, fmt.Errorf("读取日志游标边界: %w", err)
		}
		pos.Skipping = last[0] != '\n'
	}
	return pos, nil
}
