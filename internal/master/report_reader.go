package master

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Analytics must not hold the sole control-plane connection while decoding logs.
// Both pools see the same WAL. Read-only mode and busy timeout apply to every connection.
func openReportReader(db *sql.DB) (*sql.DB, error) {
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(3000)"}
	reader, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	reader.SetMaxOpenConns(2)
	reader.SetMaxIdleConns(2)
	return reader, nil
}

// Close the read transaction between batches to allow WAL checkpoints. Re-use the
// timestamp index, breaking ties by rowid when several machines report together.
func (s *Server) scanSamples(ctx context.Context, start, end int64, worker string, consume func(string, int64, []byte) error) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	const batch = 2048
	var prev int64
	query := "SELECT worker,time,rowid,body FROM samples WHERE time>=? AND time<=? AND (time>? OR rowid>?)"
	if worker != "" {
		query += " AND worker=?"
	}
	query += " ORDER BY time,rowid LIMIT ?"
	for {
		args := []any{start, end, start, prev}
		if worker != "" {
			args = append(args, worker)
		}
		rows, err := s.reportDB.QueryContext(ctx, query, append(args, batch)...)
		if err != nil {
			return err
		}
		n := 0
		for rows.Next() {
			var node string
			var raw sql.RawBytes
			if err = rows.Scan(&node, &start, &prev, &raw); err == nil {
				err = consume(node, start, raw)
			}
			if err != nil {
				rows.Close()
				return err
			}
			n++
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if n < batch {
			return nil
		}
	}
}

type reportCoverage struct {
	SkippedBytes     int64 `json:"skippedBytes,omitempty"`
	PendingBytes     int64 `json:"pendingBytes,omitempty"`
	RequestedSeconds int64 `json:"requestedSeconds"`
	WindowSeconds    int64 `json:"windowSeconds"`
	FirstSample      int64 `json:"firstSample,omitempty"`
	LastSample       int64 `json:"lastSample,omitempty"`
	Incomplete       bool  `json:"incomplete,omitempty"`
}

type sampleSpan struct {
	first, last, skipped, pending int64
	gap                           bool
}
type sampleSpans map[string]sampleSpan

// A quiet site may have no site counter. Use machine samples, including idle
// samples, to distinguish missing telemetry from zero traffic.
const gapMS = 120_000

func (spans sampleSpans) record(node string, ms, skipped, pending int64) {
	v := spans[node]
	if v.first == 0 {
		v.first = ms
	} else if ms-v.last > gapMS {
		v.gap = true
	}
	v.last = ms
	v.skipped += skipped
	v.pending = pending
	spans[node] = v
}
func (spans sampleSpans) coverage(nodes map[string]bool, end int64, requested, window time.Duration) reportCoverage {
	c := reportCoverage{RequestedSeconds: int64(requested / time.Second), WindowSeconds: int64(window / time.Second)}
	for n := range nodes {
		span := spans[n]
		c.SkippedBytes += span.skipped
		c.PendingBytes += span.pending
		if span.skipped > 0 || span.pending > 0 {
			c.Incomplete = true
		}
		if span.first == 0 || span.first > end-window.Milliseconds()+gapMS || span.last < end-gapMS || span.gap {
			c.Incomplete = true
		}
		if c.FirstSample == 0 || span.first != 0 && span.first < c.FirstSample {
			c.FirstSample = span.first
		}
		c.LastSample = max(c.LastSample, span.last)
	}
	if c.FirstSample == 0 {
		c.Incomplete = true
	}
	return c
}
