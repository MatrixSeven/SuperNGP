package worker

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

func (r *Runtime) trafficDetail(q protocol.LogQuery) (*protocol.TrafficDetail, error) {
	segments, err := logSegments(r.logPath("access"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	type pathKey struct{ host, method, path string }
	paths := make(map[pathKey]protocol.TrafficPath)
	result := &protocol.TrafficDetail{Paths: []protocol.TrafficPath{}}
	var first time.Time
	read := func(line []byte) bool {
		var row struct {
			Time   time.Time `json:"time"`
			SiteID string    `json:"siteId"`
			Host   string    `json:"host"`
			Method string    `json:"method"`
			Path   string    `json:"path"`
			Bytes  int64     `json:"bytes"`
		}
		if json.Unmarshal(line, &row) != nil || row.Time.IsZero() || row.SiteID == "" {
			return true
		}
		if first.IsZero() || row.Time.Before(first) {
			first = row.Time
		}
		if row.Time.Before(q.Since) || row.Time.After(q.Until) || q.SiteID != "" && row.SiteID != q.SiteID {
			return true
		}
		result.Requests++
		result.Bytes += row.Bytes
		path, _, _ := strings.Cut(row.Path, "?")
		if len(path) > 512 {
			path = path[:512] + "…"
		}
		key := pathKey{protocol.NormalizeHost(row.Host), row.Method, path}
		bucket, exists := paths[key]
		if !exists && len(paths) >= 4096 {
			result.Limited = true
			return true
		}
		bucket.Host, bucket.Method, bucket.Path = key.host, key.method, key.path
		bucket.Requests++
		bucket.Bytes += row.Bytes
		paths[key] = bucket
		return true
	}

	// Walk newest rotations first. Each request reads at most 16 MiB of
	// retained access logs and returns at most 20 paths.
	budget := int64(16 << 20)
	seen := make(map[string]bool)
	for _, segment := range slices.Backward(segments) {
		if budget == 0 {
			break
		}
		f, err := os.Open(segment.path)
		if errors.Is(err, os.ErrNotExist) {
			continue // The rotator can move the file between readDir and open.
		}
		if err != nil {
			return nil, err
		}
		id, size, err := fileIdentity(f)
		if err == nil && !seen[id] {
			seen[id] = true
			n := min(budget, size)
			pos := fileCursor{Skipping: n < size}
			err = readLogLines(io.NewSectionReader(f, size-n, n), &pos, read)
			budget -= n
		}
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if !first.IsZero() {
		result.First = &first
	}
	for _, path := range paths {
		result.Paths = append(result.Paths, path)
	}
	slices.SortFunc(result.Paths, func(a, b protocol.TrafficPath) int {
		switch {
		case a.Bytes > b.Bytes:
			return -1
		case a.Bytes < b.Bytes:
			return 1
		default:
			return strings.Compare(a.Host+" "+a.Method+" "+a.Path, b.Host+" "+b.Method+" "+b.Path)
		}
	})
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	result.Paths = result.Paths[:min(len(result.Paths), limit, 20)]
	return result, nil
}
