package worker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"super-ngp/internal/protocol"
	"super-ngp/internal/releasepatch"
)

func TestInvalidDeltaFallsBackToVerifiedFullWorker(t *testing.T) {
	base := bytes.Repeat([]byte("old executable\n"), 4096)
	target := bytes.Clone(base)
	copy(target[20000:], "fixed executable")
	full := protocol.Release{ID: "target", SHA256: releasepatch.SHA256(target), Size: int64(len(target))}
	patch, err := releasepatch.Encode(base, target)
	if err != nil {
		t.Fatal(err)
	}
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	delta := protocol.ReleaseDelta{Format: protocol.ReleaseDeltaFormat, BaseSHA256: releasepatch.SHA256(base),
		TargetSHA256: full.SHA256, SHA256: releasepatch.SHA256(patch), Size: int64(len(patch))}
	delta.Sign(key)
	data, _ := json.Marshal(delta)
	var negotiated, standard atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(protocol.ReleaseBaseHeader) == delta.BaseSHA256 {
			negotiated.Add(1)
			w.Header().Set(protocol.ReleaseDeltaHeader, base64.RawURLEncoding.EncodeToString(data))
			altered := bytes.Clone(patch)
			altered[len(altered)-1] ^= 1
			_, _ = w.Write(altered)
		} else {
			standard.Add(1)
			_, _ = w.Write(target)
		}
	}))
	defer server.Close()
	client := newAPI(identity{Master: server.URL, ReleasePublicKey: base64.StdEncoding.EncodeToString(public)})
	path := filepath.Join(t.TempDir(), "worker")
	got, err := downloadReleaseFile(context.Background(), client, full, path, base)
	if err != nil || got == nil || !got.Valid() || got.Mode != "full" || !got.Fallback {
		t.Fatalf("corrupt patch did not fall back: %+v, %v", got, err)
	}
	if file, err := os.ReadFile(path); err != nil || !bytes.Equal(file, target) || negotiated.Load() != 1 || standard.Load() != 1 {
		t.Fatalf("unexpected package or requests: delta=%d full=%d error=%v", negotiated.Load(), standard.Load(), err)
	}
}
