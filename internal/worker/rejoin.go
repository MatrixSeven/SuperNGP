package worker

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"super-ngp/internal/protocol"
)

// Rejoin rotates authentication in an already enrolled directory. It takes the
// launcher's lock first so an automatic agent restart cannot race the rotation.
func Rejoin(ctx context.Context, dir, token, version string) error {
	if token == "" {
		return errors.New("provide the one-time --token for the original Worker")
	}
	path := filepath.Join(dir, "identity.json")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("read original Worker identity: %w", err)
	}
	supervisor, err := acquire(dir, "supervisor.lock")
	if err != nil {
		return fmt.Errorf("stop the Go Worker service before rejoining: %w", err)
	}
	defer supervisor.Close()
	agent, err := acquire(dir, "worker.lock")
	if err != nil {
		return fmt.Errorf("stop the Go Worker agent before rejoining: %w", err)
	}
	defer agent.Close()
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var id identity
	if err := json.Unmarshal(raw, &id); err != nil {
		return fmt.Errorf("read original Worker identity: %w", err)
	}
	// HTTP can only be present here if the original enrollment allowed it.
	master, err := validateMaster(id.Master, true)
	if err != nil {
		return fmt.Errorf("original Master address: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(id.ReleasePublicKey)
	if !identifier.MatchString(id.NodeID) || err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("original node ID or release public key is invalid")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	req := protocol.JoinRequest{Token: token, Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Version: version, ExpectedNodeID: id.NodeID, ExpectedReleasePublicKey: id.ReleasePublicKey}
	var res protocol.JoinResponse
	// The previous Bearer may already belong to a stale backup.
	if err := newAPI(identity{Master: master}).post(ctx, protocol.RejoinPath, req, &res); err != nil {
		return err
	}
	newToken, err := base64.RawURLEncoding.DecodeString(res.Token)
	if res.NodeID != id.NodeID || res.ReleasePublicKey != id.ReleasePublicKey || err != nil || len(newToken) != 32 {
		return errors.New("Master did not return credentials for the original node and release key")
	}
	// Preserve fields written by other Worker versions when updating this one credential.
	for k := range fields {
		if strings.EqualFold(k, "Token") || strings.EqualFold(k, "DetachPending") {
			delete(fields, k)
		}
	}
	fields["Token"], _ = json.Marshal(res.Token)
	return writeJSON(path, fields)
}
