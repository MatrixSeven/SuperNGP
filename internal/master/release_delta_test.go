package master

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"super-ngp/internal/protocol"
	"super-ngp/internal/releasepatch"
)

func TestReleaseDeltaUsesExactBaselineAcrossPlatforms(t *testing.T) {
	f := newFixture(t)
	base := make([]byte, 1<<20)
	random := rand.NewChaCha8([32]byte{1})
	_, _ = random.Read(base)
	target := bytes.Clone(base)
	copy(target[40000:], []byte("changed executable code"))
	root := filepath.Join(f.core.opts.DataDir, "releases")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []struct{ os, arch string }{
		{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"},
	} {
		t.Run(platform.os+"/"+platform.arch, func(t *testing.T) {
			_, token := f.node(platform.os + "-" + platform.arch)
			join := joinInput(token)
			join.OS, join.Arch, join.Version = platform.os, platform.arch, "old"
			var worker protocol.JoinResponse
			f.call("POST", protocol.JoinPath, join, 200, "", &worker)
			for _, item := range []struct {
				id, version string
				file        []byte
			}{{platform.os + platform.arch + "-old", "old", base}, {platform.os + platform.arch + "-next", "next", target}} {
				rel := protocol.Release{ID: item.id, Version: item.version, OS: platform.os, Arch: platform.arch,
					SHA256: releasepatch.SHA256(item.file), Size: int64(len(item.file))}
				if err := put(f.core.db, "release", rel.ID, rel); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, rel.ID), item.file, 0600); err != nil {
					t.Fatal(err)
				}
			}
			releaseID := platform.os + platform.arch + "-next"
			f.call("POST", "/api/nodes/"+worker.NodeID+"/update", map[string]string{"release_id": releaseID}, 200, "", nil)
			download := func(sha string) ([]byte, string) {
				t.Helper()
				req, err := http.NewRequest("GET", f.server.URL+protocol.ReleasePath+releaseID, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+worker.Token)
				if sha != "" {
					req.Header.Set(protocol.ReleaseBaseHeader, sha)
				}
				resp, err := f.client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != 200 {
					t.Fatalf("unexpected response %d: %v", resp.StatusCode, err)
				}
				return body, resp.Header.Get(protocol.ReleaseDeltaHeader)
			}
			patch, header := download(releasepatch.SHA256(base))
			var delta protocol.ReleaseDelta
			data, err := base64.RawURLEncoding.DecodeString(header)
			if err != nil || json.Unmarshal(data, &delta) != nil || delta.Verify(worker.ReleasePublicKey) != nil ||
				delta.BaseSHA256 != releasepatch.SHA256(base) || delta.TargetSHA256 != releasepatch.SHA256(target) ||
				delta.Size != int64(len(patch)) || delta.SHA256 != releasepatch.SHA256(patch) || len(patch) > len(target)/10 {
				t.Fatalf("invalid or oversized signed delta: %d versus %d bytes", len(patch), len(target))
			}
			result, err := releasepatch.Decode(base, patch, int64(len(target)))
			if err != nil || !bytes.Equal(result, target) {
				t.Fatalf("delta did not restore exact bytes: %v", err)
			}
			for _, unknown := range []string{"", releasepatch.SHA256([]byte("same version, different file"))} {
				body, header := download(unknown)
				if header != "" || !bytes.Equal(body, target) {
					t.Fatal("unmatched or older Worker did not receive full binary")
				}
			}
		})
	}
}
