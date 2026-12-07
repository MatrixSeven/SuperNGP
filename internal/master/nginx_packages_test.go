package master

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestNginxPackageDownloadRequiresAuthenticationAndValidChecksum(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.core.opts.ArtifactsDir, "nginx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const name = "debian-13-amd64.deb"
	const content = "signed-staging-package"
	path := "/api/bootstrap/nginx/" + name
	checksum := hash(content)
	_, token := f.node("nginx-package-worker")
	f.call("GET", path, nil, 404, "", nil)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".sha256"), []byte(checksum+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	names := f.core.availableNginxPackages()
	if len(names) != 1 || names[0] != name {
		t.Fatalf("wrong package inventory: %v", names)
	}
	for _, authorized := range []bool{false, true} {
		req, err := http.NewRequest(http.MethodGet, f.server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if authorized {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !authorized && res.StatusCode != 401 {
			t.Fatalf("anonymous download returned %d", res.StatusCode)
		}
		if authorized && (res.StatusCode != 200 || string(body) != content || res.Header.Get("X-NGP-SHA256") != checksum) {
			t.Fatalf("authenticated download returned %d, content %q", res.StatusCode, body)
		}
	}
	f.call("POST", "/api/worker/join", joinInput(token), 200, "", nil)
	if err := os.WriteFile(filepath.Join(dir, name), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	f.call("GET", path, nil, 503, "", nil)
}
