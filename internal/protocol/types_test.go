package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestWorkerReleaseSignatureCoversTargetAndContent(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(public)
	release := Release{ID: "xyz", Version: "v1.2.3", OS: "linux", Arch: "arm64", SHA256: "content-sha", Size: 250}
	release.Sign(private)
	if err := release.Verify(publicKey); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Release){
		func(r *Release) { r.OS = "windows" },
		func(r *Release) { r.Arch = "amd64" },
		func(r *Release) { r.SHA256 = "different" },
		func(r *Release) { r.Version = "v1.2.4" },
		func(r *Release) { r.Size++ },
		func(r *Release) { r.ID = "other" },
	} {
		changed := release
		mutate(&changed)
		if err := changed.Verify(publicKey); err == nil {
			t.Fatal("mutated release signature accepted")
		}
	}
}
