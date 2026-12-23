package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestContainerReusesIdentityAndConsumesRejoinFile(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in protocol.JoinRequest
		if req.URL.Path != protocol.RejoinPath || json.NewDecoder(req.Body).Decode(&in) != nil ||
			in.Token != "fresh" || in.ExpectedNodeID != "original" || in.ExpectedReleasePublicKey != key {
			t.Error("expected rejoin bound to original identity")
		}
		json.NewEncoder(w).Encode(protocol.JoinResponse{NodeID: "original", Token: token, ReleasePublicKey: key})
	}))
	defer s.Close()
	dir := t.TempDir()
	idPath := filepath.Join(dir, "identity.json")
	id := identity{NodeID: "original", Master: s.URL, ReleasePublicKey: key}
	if err := writeJSON(idPath, id); err != nil {
		t.Fatal(err)
	}
	opts := LocalOptions{DataDir: dir}
	if err := enrollContainer(t.Context(), opts, "missing-secret"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rejoin-token")
	if err := os.WriteFile(path, []byte("fresh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := enrollContainer(t.Context(), opts, ""); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(idPath, &id); err != nil || id.Token != token {
		t.Fatal("rejoin did not update the persisted credential")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejoin token not consumed")
	}
}

func TestRealContainerRestartAndImageOnlyUpgrade(t *testing.T) {
	r, dir := testRuntime(t)
	var joins atomic.Int32
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	reports := make(chan protocol.SyncRequest, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case protocol.JoinPath:
			var in protocol.JoinRequest
			if json.NewDecoder(req.Body).Decode(&in) != nil || in.Token != "initial" || joins.Add(1) != 1 {
				t.Error("unexpected enrollment")
			}
			json.NewEncoder(w).Encode(protocol.JoinResponse{NodeID: "one", Token: "issued", ReleasePublicKey: key})
		case protocol.SyncPath:
			var in protocol.SyncRequest
			if json.NewDecoder(req.Body).Decode(&in) != nil || req.Header.Get("Authorization") != "Bearer issued" {
				t.Error("unexpected Worker sync")
			}
			select {
			case reports <- in:
			case <-req.Context().Done():
				return
			}
			out := protocol.SyncResponse{}
			if in.Version == "initial" && in.AppliedRevision == 0 {
				out.Snapshot = &protocol.Snapshot{Revision: 1}
				out.Release = &protocol.Release{ID: "legacy"}
			}
			json.NewEncoder(w).Encode(out)
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
		}
	}))
	defer s.Close()
	file := filepath.Join(dir, "join-token")
	if err := os.WriteFile(file, []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"initial", "updated"} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		opts := LocalOptions{DataDir: dir, Version: version}
		if version == "initial" {
			opts.Master, opts.Nginx = s.URL, r.Binary
		}
		done := make(chan error, 1)
		go func() { done <- Container(ctx, opts, file) }()
		check := func() protocol.SyncRequest {
			t.Helper()
			select {
			case in := <-reports:
				if in.Version != version || in.ApplyError != "" || !slices.Contains(in.Capabilities, protocol.DockerCapability) {
					t.Errorf("unexpected heartbeat: %+v", in)
				}
				return in
			case err := <-done:
				cancel()
				t.Fatalf("unexpected container exit: %v", err)
			case <-ctx.Done():
				t.Fatal("timeout awaiting Nginx recovery")
			}
			return protocol.SyncRequest{}
		}
		report := check()
		if version == "initial" {
			report = check()
			if report.Upgrade == nil || report.Upgrade.Status != "failed" || report.Upgrade.ReleaseID != "legacy" {
				t.Error("Worker binary upgrade should have been rejected")
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if report.AppliedRevision != 1 {
			t.Fatal("did not start or restore Nginx")
		}
		var id identity
		if err := readJSON(filepath.Join(dir, "identity.json"), &id); err != nil || id.Nginx != filepath.Join(dir, "runtime", "nginx") {
			t.Fatal("Nginx did not persist on the data volume")
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("join token file remains")
		}
		if _, live := r.actual(); live {
			t.Fatal("container exited with Nginx still running")
		}
	}
}
