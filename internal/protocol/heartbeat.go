package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// NodeInfoTag identifies the machine metadata registered on a full sync.
func NodeInfoTag(version, nginxVersion string, capabilities []string) string {
	data, _ := json.Marshal(struct {
		Version      string
		NginxVersion string
		Capabilities []string
	}{version, nginxVersion, capabilities})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}
