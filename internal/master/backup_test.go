package master

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"super-ngp/internal/protocol"
)

func TestOnlineBackupIncludesValidatedWorkerRelease(t *testing.T) {
	dataDir := t.TempDir()
	f := fixtureAt(t, dataDir)
	const binary = "release bytes"
	release := protocol.Release{ID: id(), Size: int64(len(binary)), SHA256: hash(binary)}
	if err := put(f.core.db, "release", release.ID, release); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	env := filepath.Join(root, "master.env")
	files := map[string]string{
		filepath.Join(dataDir, "releases", release.ID):       binary,
		filepath.Join(dataDir, "acme", "account", "key.der"): "account key",
		env: "PUBLIC_URL=https://ngp.example.test",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	output := filepath.Join(root, "backup")
	if err := Backup(context.Background(), dataDir, output, env); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(output, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved, err := load[protocol.Release](db, "release", release.ID)
	if err != nil || saved.SHA256 != release.SHA256 {
		t.Fatalf("release in snapshot = %+v, %v", saved, err)
	}
	for path, content := range map[string]string{
		filepath.Join("releases", release.ID):       binary,
		filepath.Join("acme", "account", "key.der"): "account key",
		"deployment.env": files[env],
	} {
		got, err := os.ReadFile(filepath.Join(output, path))
		if err != nil || string(got) != content {
			t.Fatalf("incorrect backup file %s: %v", path, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dataDir, "releases", release.ID), []byte("changed data"), 0600); err != nil {
		t.Fatal(err)
	}
	rejected := filepath.Join(root, "rejected")
	if err := Backup(context.Background(), dataDir, rejected, env); err == nil {
		t.Fatal("backup accepted a release that did not match SQLite")
	}
	if _, err := os.Stat(rejected); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete destination is visible: %v", err)
	}
}

func TestResetAdminPasswordRevokesSessions(t *testing.T) {
	dir := t.TempDir()
	f := fixtureAt(t, dir)
	f.call("GET", "/readyz", nil, 200, "", nil)
	old, err := load[administrator](f.core.db, "system", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := ResetAdminPassword(context.Background(), dir, "new-test-password"); err != nil {
		t.Fatal(err)
	}
	f.call("GET", "/api/session", nil, 401, "", nil)
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "test-only-password"}, 401, "", nil)
	if err := f.core.startSession(httptest.NewRecorder(), httptest.NewRequest("POST", f.server.URL, nil), old.Hash); err == nil {
		t.Fatal("pending login using the old hash cannot issue a new session")
	}
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "new-test-password"}, 200, "", nil)
	f.call("GET", "/api/session", nil, 200, "", nil)
}
