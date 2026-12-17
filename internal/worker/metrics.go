package worker

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync/atomic"
	"time"

	"super-ngp/internal/protocol"
)

type metricsWork struct {
	runtime Runtime
	ack     time.Time
}

type metricsMaintenance struct {
	work chan metricsWork
	head atomic.Pointer[protocol.Metrics]
}

// Statistics I/O may lag or stall. Heartbeats only offer a snapshot of the
// runtime and read the last published sample. At most one pass waits in line.
func startMetrics(ctx context.Context) *metricsMaintenance {
	m := &metricsMaintenance{work: make(chan metricsWork, 1)}
	go m.run(ctx)
	return m
}

func (m *metricsMaintenance) schedule(r *Runtime, ack time.Time) {
	select {
	case m.work <- metricsWork{runtime: *r, ack: ack}:
	default:
	}
}

func (m *metricsMaintenance) run(ctx context.Context) {
	var box *metricsOutbox
	var lastCapture time.Time
	var lastError string
	var work metricsWork
	var catchUp <-chan time.Time
	const interval = 3 * time.Second
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case work = <-m.work:
		case <-catchUp:
			catchUp = nil
			work.ack = time.Time{}
		}
		r := &work.runtime
		var err error
		if box != nil {
			if head := box.first(); head != nil && head.Time.Equal(work.ack) {
				err = box.acknowledge(work.ack)
				m.head.Store(box.first())
			}
		}
		if time.Since(lastCapture) >= interval {
			lastCapture = time.Now()
			if box == nil {
				box, err = openMetrics(r)
			}
			if box != nil && err == nil {
				err = box.capture(r)
				m.head.Store(box.first())
			}
			catchUp = nil
			if box != nil && err == nil && box.sampler.catchUp {
				catchUp = time.After(interval)
			}
			err = errors.Join(err, r.rotate())
		}
		if err != nil {
			if err.Error() != lastError {
				lastError = err.Error()
				r.note("warn", "metrics/log maintenance: "+lastError)
			}
		} else {
			lastError = ""
		}
	}
}

// The offsets and unsent deltas share a single atomic commit. A crash can
// therefore replay a whole sample, but never advance past an unreported request.
// Master deduplicates the immutable oldest sample by (node, timestamp).
type metricsCheckpoint struct {
	Cursors      map[string]fileCursor `json:"cursors"`
	Pending      []protocol.Metrics    `json:"pending,omitempty"`
	LastTime     time.Time             `json:"lastTime"`
	StubRequests int64                 `json:"stubRequests,omitempty"`
	HasStub      bool                  `json:"hasStub,omitempty"`
}
type metricsOutbox struct {
	path    string
	sampler *sampler
	disk    metricsCheckpoint
}

func openMetrics(r *Runtime) (*metricsOutbox, error) {
	o := &metricsOutbox{path: filepath.Join(r.Dir, "metrics.json")}
	err := readJSON(o.path, &o.disk)
	if errors.Is(err, os.ErrNotExist) {
		o.sampler, err = newSampler(r)
		if err != nil {
			return nil, err
		}
		o.disk.Cursors = o.sampler.cursors
		if err = o.save(o.disk); err != nil {
			return nil, err
		}
		return o, nil
	}
	if err != nil {
		return nil, err
	}
	if o.disk.Cursors == nil {
		return nil, errors.New("invalid metrics checkpoint")
	}
	o.sampler = &sampler{cursors: o.disk.Cursors, hasRequests: o.disk.HasStub, previousRequests: o.disk.StubRequests}
	return o, nil
}
func (o *metricsOutbox) save(next metricsCheckpoint) error {
	blob, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = atomicWrite(o.path, blob, 0600); err != nil {
		return err
	}
	o.disk = next
	return nil
}
func (o *metricsOutbox) capture(r *Runtime) error {
	// collect builds a new cursor map. Preserve both disk and memory positions
	// when reading a log or persisting the checkpoint fails.
	s := *o.sampler
	m, err := s.collect(r)
	if err != nil {
		return err
	}
	if m.Time.UnixMilli() <= o.disk.LastTime.UnixMilli() {
		m.Time = time.UnixMilli(o.disk.LastTime.UnixMilli() + 1).UTC()
	}
	next := o.disk
	next.Cursors = s.cursors
	next.StubRequests = s.previousRequests
	next.HasStub = s.hasRequests
	next.LastTime = m.Time
	next.Pending = queueMetrics(o.disk.Pending, *m)
	if err := o.save(next); err != nil {
		return err
	}
	o.sampler = &s
	return nil
}
func (o *metricsOutbox) first() *protocol.Metrics {
	if len(o.disk.Pending) == 0 {
		return nil
	}
	return &o.disk.Pending[0]
}
func (o *metricsOutbox) acknowledge(t time.Time) error {
	head := o.first()
	if head == nil || !head.Time.Equal(t) {
		return errors.New("unexpected metrics acknowledgement")
	}
	next := o.disk
	next.Pending = next.Pending[1:]
	return o.save(next)
}
func queueMetrics(existing []protocol.Metrics, newest protocol.Metrics) []protocol.Metrics {
	if len(existing) == 0 {
		return []protocol.Metrics{newest}
	}
	queue := make([]protocol.Metrics, 1, len(existing)+1)
	queue[0] = existing[0] // May already have been accepted by Master.
	var bucketStart time.Time
	add := func(m protocol.Metrics) {
		age := newest.Time.Sub(m.Time)
		if age > 90*24*time.Hour {
			return
		} // Beyond the longest Master retention policy.
		if age > 24*time.Hour {
			m.BlocklistHits = nil
		}
		if age > 3*time.Minute {
			m.AutoBanHits = nil
		}
		width := time.Minute
		if age >= 48*time.Hour {
			width = 24 * time.Hour
		} else if age >= 2*time.Hour {
			width = time.Hour
		}
		bucket := m.Time.UTC().Truncate(width)
		if len(queue) > 1 && bucket.Equal(bucketStart) {
			if merged, ok := mergeMetrics(queue[len(queue)-1], m); ok {
				queue[len(queue)-1] = merged
				return
			}
		}
		queue = append(queue, m)
		bucketStart = bucket
	}
	for _, m := range existing[1:] {
		add(m)
	}
	add(newest)
	const maxSamples = 256
	if len(queue) > maxSamples {
		copy(queue[1:], queue[len(queue)-maxSamples+1:])
		queue = queue[:maxSamples]
	}
	return queue
}
func mergeMetrics(a, b protocol.Metrics) (protocol.Metrics, bool) {
	bySite := make(map[string]protocol.SiteMetrics, len(a.Sites))
	for _, s := range a.Sites {
		bySite[s.SiteID] = s
	}
	for _, s := range b.Sites {
		v := bySite[s.SiteID]
		v.SiteID = s.SiteID
		v.Requests += s.Requests
		v.Errors4xx += s.Errors4xx
		v.Errors5xx += s.Errors5xx
		v.Bytes += s.Bytes
		v.SumLatencyMS += s.SumLatencyMS
		bySite[s.SiteID] = v
	}
	// Master accepts at most 4096 site rows in a sample. Distinct sites from
	// successive deployments may exceed that number even if each sample fits.
	if len(bySite) > 4096 {
		return protocol.Metrics{}, false
	}
	byHost := make(map[protocol.HostKey]protocol.HostMetrics, len(a.Hosts))
	for _, row := range a.Hosts {
		byHost[row.Key()] = row
	}
	for _, row := range b.Hosts {
		key := row.Key()
		merged := byHost[key]
		merged.SiteID, merged.Host = key.SiteID, key.Host
		merged.Add(row)
		byHost[key] = merged
	}
	if len(byHost) > protocol.MaxHostMetrics {
		return protocol.Metrics{}, false
	}
	hits := a.BlocklistHits
	if len(b.BlocklistHits) > 0 {
		hits = make(map[string]int64, len(a.BlocklistHits)+len(b.BlocklistHits))
		maps.Copy(hits, a.BlocklistHits)
		for id, count := range b.BlocklistHits {
			hits[id] += count
		}
		if len(hits) > protocol.MaxHostMetrics {
			return protocol.Metrics{}, false
		}
	}
	b.BlocklistHits = hits
	if len(a.AutoBanHits) > 0 && len(b.AutoBanHits) < protocol.MaxAutoBanHits {
		events := slices.Concat(a.AutoBanHits, b.AutoBanHits)
		b.AutoBanHits = events[max(0, len(events)-protocol.MaxAutoBanHits):]
	}
	b.Hosts = slices.Collect(maps.Values(byHost))
	sort.Slice(b.Hosts, func(i, j int) bool {
		if b.Hosts[i].SiteID != b.Hosts[j].SiteID {
			return b.Hosts[i].SiteID < b.Hosts[j].SiteID
		}
		return b.Hosts[i].Host < b.Hosts[j].Host
	})
	b.Requests += a.Requests
	b.LogSkippedBytes += a.LogSkippedBytes
	b.LogLagSeconds = max(a.LogLagSeconds, b.LogLagSeconds)
	b.Sites = slices.Collect(maps.Values(bySite))
	sort.Slice(b.Sites, func(i, j int) bool { return b.Sites[i].SiteID < b.Sites[j].SiteID })
	return b, true
}
