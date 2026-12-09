package protocol

import (
	"math"
	"slices"
	"time"
)

type LogStats struct {
	Total        int64         `json:"total"`
	Status2xx    int64         `json:"2xx"`
	Status3xx    int64         `json:"3xx"`
	Status4xx    int64         `json:"4xx"`
	Status5xx    int64         `json:"5xx"`
	Slow         int64         `json:"slow"`
	First        *time.Time    `json:"first,omitempty"`
	Last         *time.Time    `json:"last,omitempty"`
	ScannedBytes int64         `json:"scannedBytes"`
	Partial      bool          `json:"partial"`
	LatencySum   float64       `json:"latencySum,omitempty"`
	Latency      map[int]int64 `json:"latency,omitempty"`
	Avg          float64       `json:"avg"`
	P95          float64       `json:"p95"`
}

func (s *LogStats) Observe(entry LogEntry) {
	s.Total++
	switch entry.Status / 100 {
	case 2:
		s.Status2xx++
	case 3:
		s.Status3xx++
	case 4:
		s.Status4xx++
	case 5:
		s.Status5xx++
	}
	if entry.DurationMS >= 1000 {
		s.Slow++
	}
	if entry.Kind == "access" && entry.DurationMS >= 0 {
		// Mergeable buckets keep percentile data independent of the page size.
		if s.Latency == nil {
			s.Latency = make(map[int]int64)
		}
		const maxLatencyMS = 24 * 60 * 60 * 1000
		duration := min(entry.DurationMS, maxLatencyMS)
		s.LatencySum += entry.DurationMS
		s.Latency[int(math.Round(16*math.Log2(1+duration)))]++
	}
}

func (s *LogStats) ObserveTime(t time.Time) {
	if s.First == nil || t.Before(*s.First) {
		s.First = &t
	}
	if s.Last == nil || t.After(*s.Last) {
		s.Last = &t
	}
}

func (s *LogStats) Merge(other LogStats) {
	s.Total += other.Total
	s.Status2xx += other.Status2xx
	s.Status3xx += other.Status3xx
	s.Status4xx += other.Status4xx
	s.Status5xx += other.Status5xx
	s.Slow += other.Slow
	s.ScannedBytes += other.ScannedBytes
	s.Partial = s.Partial || other.Partial
	if other.First != nil && (s.First == nil || other.First.Before(*s.First)) {
		s.First = other.First
	}
	if other.Last != nil && (s.Last == nil || other.Last.After(*s.Last)) {
		s.Last = other.Last
	}
	s.LatencySum += other.LatencySum
	if len(other.Latency) > 0 && s.Latency == nil {
		s.Latency = make(map[int]int64)
	}
	for bucket, count := range other.Latency {
		s.Latency[bucket] += count
	}
}

func (s *LogStats) Summarize() {
	var count int64
	keys := make([]int, 0, len(s.Latency))
	for k, n := range s.Latency {
		count += n
		keys = append(keys, k)
	}
	if count > 0 {
		s.Avg = s.LatencySum / float64(count)
		target := int64(math.Ceil(0.95 * float64(count)))
		slices.Sort(keys)
		for _, k := range keys {
			target -= s.Latency[k]
			if target <= 0 {
				s.P95 = math.Exp2(float64(k)/16) - 1
				break
			}
		}
	}
	s.LatencySum, s.Latency = 0, nil
}
