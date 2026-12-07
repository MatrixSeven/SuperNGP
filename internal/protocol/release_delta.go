package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
)

const (
	ReleaseBaseHeader  = "X-Ngp-Release-Base"
	ReleaseDeltaHeader = "X-Ngp-Release-Delta"
	ReleaseDeltaFormat = "bsdiff40-v1"
)

type ReleaseDelta struct {
	Format       string `json:"format"`
	BaseSHA256   string `json:"baseSha256"`
	TargetSHA256 string `json:"targetSha256"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	Signature    string `json:"signature"`
}

func (d ReleaseDelta) signatureMessage() []byte {
	d.Signature = ""
	data, _ := json.Marshal(d)
	return data
}

func (d *ReleaseDelta) Sign(key ed25519.PrivateKey) {
	d.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, d.signatureMessage()))
}

func (d ReleaseDelta) Verify(publicKey string) error {
	return verifyReleaseSignature(publicKey, d.Signature, d.signatureMessage())
}

type ReleaseTransfer struct {
	Mode       string `json:"mode"`
	DeltaBytes int64  `json:"deltaBytes,omitempty"`
	FullBytes  int64  `json:"fullBytes"`
	Fallback   bool   `json:"fallback,omitempty"`
}

func (t *ReleaseTransfer) Valid() bool {
	return t != nil && t.FullBytes > 0 && t.FullBytes <= 128<<20 &&
		(t.Mode == "full" && t.DeltaBytes == 0 || t.Mode == "delta" && t.DeltaBytes > 0 && t.DeltaBytes < t.FullBytes && !t.Fallback)
}
