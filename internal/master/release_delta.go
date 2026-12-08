package master

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/releasepatch"
)

type releasePair struct {
	base, target string
}

type cachedReleaseDelta struct {
	pair releasePair
	info protocol.ReleaseDelta
	body []byte
}

type releaseDeltaJob struct {
	pair   releasePair
	done   chan struct{}
	result cachedReleaseDelta
}

// One build at a time, independent of Worker sync and database transactions.
// Cache small results by exact hashes so replicas of the same Worker share a patch.
type releaseDeltaCache struct {
	mu      sync.Mutex
	job     *releaseDeltaJob
	entries []cachedReleaseDelta
	bytes   int
}

func (c *releaseDeltaCache) get(ctx context.Context, pair releasePair, build func() cachedReleaseDelta) cachedReleaseDelta {
	c.mu.Lock()
	for _, entry := range c.entries {
		if entry.pair == pair {
			c.mu.Unlock()
			return entry
		}
	}
	job := c.job
	if job != nil && job.pair != pair {
		c.mu.Unlock()
		return cachedReleaseDelta{}
	}
	if job == nil {
		job = &releaseDeltaJob{pair: pair, done: make(chan struct{})}
		c.job = job
		go c.finish(job, build)
	}
	c.mu.Unlock()

	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case <-job.done:
		return job.result
	case <-wait.Done():
		return cachedReleaseDelta{}
	}
}

func (c *releaseDeltaCache) finish(job *releaseDeltaJob, build func() cachedReleaseDelta) {
	entry := build()
	entry.pair = job.pair
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.entries) >= 16 || c.bytes+len(entry.body) > 32<<20 {
		c.bytes -= len(c.entries[0].body)
		c.entries[0] = cachedReleaseDelta{}
		c.entries = c.entries[1:]
	}
	c.entries = append(c.entries, entry)
	c.bytes += len(entry.body)
	job.result = entry
	c.job = nil
	close(job.done)
}

func (s *Server) releaseDelta(w http.ResponseWriter, r *http.Request, node Node, target protocol.Release) bool {
	base := r.Header.Get(protocol.ReleaseBaseHeader)
	if r.Method != http.MethodGet || r.Header.Get("Range") != "" ||
		target.Size <= 0 || target.Size > releasepatch.MaxBinary ||
		len(base) != 64 || base == target.SHA256 || strings.ToLower(base) != base {
		return false
	}
	if _, err := hex.DecodeString(base); err != nil {
		return false
	}
	source := s.releaseDeltaSource(node, target, base)
	key, err := load[signingKey](s.db, "system", "release-key")
	if source == "" || err != nil || len(key) != ed25519.PrivateKeySize {
		return false
	}
	targetPath := filepath.Join(s.opts.DataDir, "releases", target.ID)
	pair := releasePair{base: base, target: target.SHA256}
	entry := s.deltas.get(r.Context(), pair, func() cachedReleaseDelta {
		return buildReleaseDelta(pair, source, targetPath, target.Size, key)
	})
	if len(entry.body) == 0 {
		return false
	}
	metadata, _ := json.Marshal(entry.info)
	w.Header().Set(protocol.ReleaseDeltaHeader, base64.RawURLEncoding.EncodeToString(metadata))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(entry.body)
	return true
}

func (s *Server) releaseDeltaSource(node Node, target protocol.Release, base string) string {
	releases, err := list[protocol.Release](s.db, "release")
	if err != nil {
		return ""
	}
	for _, rel := range releases {
		if rel.SHA256 == base && normalizeVersion(rel.Version) == normalizeVersion(node.Version) && rel.OS == target.OS && rel.Arch == target.Arch && rel.Size > 0 && rel.Size <= releasepatch.MaxBinary {
			return filepath.Join(s.opts.DataDir, "releases", rel.ID)
		}
	}
	if node.Version == s.opts.Version {
		return filepath.Join(s.opts.ArtifactsDir, workerArtifactName(target.OS, target.Arch))
	}
	return ""
}

func buildReleaseDelta(pair releasePair, source, target string, size int64, key signingKey) cachedReleaseDelta {
	base, err := releasepatch.ReadBinary(source)
	if err != nil || releasepatch.SHA256(base) != pair.base {
		return cachedReleaseDelta{}
	}
	next, err := releasepatch.ReadBinary(target)
	if err != nil || int64(len(next)) != size || releasepatch.SHA256(next) != pair.target {
		return cachedReleaseDelta{}
	}
	body, err := releasepatch.Encode(base, next)
	if err != nil {
		return cachedReleaseDelta{}
	}
	// Compare to the gzip representation that normal Worker downloads receive.
	var gzipSize sizeCounter
	archive := gzip.NewWriter(&gzipSize)
	_, _ = archive.Write(next)
	_ = archive.Close()
	if len(body)*100 >= int(gzipSize)*85 {
		return cachedReleaseDelta{}
	}
	info := protocol.ReleaseDelta{
		Format: protocol.ReleaseDeltaFormat, BaseSHA256: pair.base, TargetSHA256: pair.target,
		SHA256: releasepatch.SHA256(body), Size: int64(len(body)),
	}
	info.Sign(ed25519.PrivateKey(key))
	return cachedReleaseDelta{info: info, body: body}
}

type sizeCounter int

func (s *sizeCounter) Write(b []byte) (int, error) {
	*s += sizeCounter(len(b))
	return len(b), nil
}
