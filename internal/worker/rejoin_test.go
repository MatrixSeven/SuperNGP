package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"super-ngp/internal/protocol"
)

func TestRejoinOnlyChangesOriginalCredential(t *testing.T) {
	dir := t.TempDir()
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	newToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	calls := 0
	answer := protocol.JoinResponse{NodeID: "original", ReleasePublicKey: key, Token: newToken}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req protocol.JoinRequest
		if r.URL.Path != protocol.RejoinPath || r.Method != "POST" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.ExpectedNodeID != "original" || req.ExpectedReleasePublicKey != key || req.Token != "one-time" {
			t.Error("incorrect rejoin request")
		}
		json.NewEncoder(w).Encode(answer)
	}))
	defer server.Close()
	path := filepath.Join(dir, "identity.json")
	original := map[string]string{"Master": server.URL, "NodeID": "original", "Token": "previous", "Nginx": "/original/nginx", "ReleasePublicKey": key, "futureField": "unchanged"}
	if err := writeJSON(path, original); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before := func() {
		t.Helper()
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, after) {
			t.Fatal("original identity modified on failure")
		}
	}
	for _, name := range []string{"worker.lock", "supervisor.lock"} {
		f, err := acquire(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if Rejoin(context.Background(), dir, "one-time", "build") == nil {
			t.Fatal("accepted an active agent or supervisor")
		}
		f.Close()
		before()
	}
	if calls != 0 {
		t.Fatal("sent one-time credentials while Worker running")
	}
	answer.NodeID = "wrong-node"
	if Rejoin(context.Background(), dir, "one-time", "build") == nil {
		t.Fatal("incorrect node accepted")
	}
	before()
	answer.NodeID = "original"
	answer.ReleasePublicKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	if Rejoin(context.Background(), dir, "one-time", "build") == nil {
		t.Fatal("incorrect key accepted")
	}
	before()
	answer.ReleasePublicKey = key
	if err := Rejoin(context.Background(), dir, "one-time", "build"); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := readJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	for k, v := range original {
		if k == "Token" {
			v = newToken
		}
		if got[k] != v {
			t.Fatalf("unexpected identity field: %s", k)
		}
	}
	if calls != 3 {
		t.Fatalf("unexpected requests: %d", calls)
	}
}
