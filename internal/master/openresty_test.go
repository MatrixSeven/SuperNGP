package master

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestOpenRestyOfficialRepository(t *testing.T) {
	dir := os.Getenv("NGP_TEST_OPENRESTY_REPOSITORY")
	if dir == "" {
		t.Skip("set NGP_TEST_OPENRESTY_REPOSITORY to a new output directory for live RPM tests")
	}
	f := newFixture(t)
	var status openRestyCheck
	f.call("POST", "/api/nginx/openresty/check", nil, 200, "", &status)
	if !status.Running {
		t.Fatal(status)
	}
	for status.Running {
		time.Sleep(250 * time.Millisecond)
		f.call("GET", "/api/nginx/openresty", nil, 200, "", &status)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		p := status.Platforms[arch]
		t.Log(arch, p)
		if p.Error != "" || p.Latest == "" {
			t.Fatalf("failed to fetch %s: %+v", arch, p)
		}
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var releases []protocol.Release
	f.call("GET", "/api/nginx/releases", nil, 200, "", &releases)
	if len(releases) != 2 || releases[0].Arch == releases[1].Arch {
		t.Fatalf("expected two packages, got %+v", releases)
	}
	for _, r := range releases {
		name := "nginx-linux-" + r.Arch + "-" + r.Version
		b := f.call("GET", "/api/bootstrap/nginx/"+name, nil, 200, "", nil)
		if int64(len(b)) != r.Size || hash(string(b)) != r.SHA256 {
			t.Fatal("download mismatch")
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
		t.Log(name, r.Size, r.SHA256)
	}
}

func TestOpenRestyRuntimePackages(t *testing.T) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	fmt.Fprint(w, "<metadata>")
	for _, name := range []string{"g/glibc-2.34-290.el9_9.3", "g/glibc-2.34-290.el9_9.1", "g/glibc-common-2.34-291.el9", "l/libgcc-11.5.0-17.el9_9", "l/libxcrypt-4.4.18-3.el9"} {
		fmt.Fprintf(w, `<package><location href="Packages/%s.x86_64.rpm"/><checksum>%s</checksum></package>`, name, strings.Repeat("1", 64))
	}
	fmt.Fprint(w, "</metadata>")
	w.Close()
	pkgs, err := runtimeRPMs(buf.Bytes(), "x86_64")
	if err != nil || len(pkgs) != 3 || pkgs[0].Location.Path != "Packages/g/glibc-2.34-290.el9_9.3.x86_64.rpm" {
		t.Fatal(pkgs, err)
	}
	if _, err = runtimeRPMs(buf.Bytes(), "aarch64"); err == nil {
		t.Fatal("selected dependencies for a different architecture")
	}
}

func TestOpenRestyPackageSelection(t *testing.T) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	fmt.Fprint(w, "<metadata>")
	for _, name := range []string{"openresty-1.31.10.1-2", "openresty-1.31.9.1-1", "openresty-1.31.10.1-1", "openresty-debug-1.33.0.1-1", "openresty-openssl3-3.5.10-1", "openresty-openssl3-3.5.9-1", "openresty-zlib-1.3.2-1", "openresty-pcre2-10.49-1"} {
		fmt.Fprintf(w, `<package><location href="%s.el9.x86_64.rpm"/><checksum>%s</checksum></package>`, name, strings.Repeat("1", 64))
	}
	fmt.Fprint(w, "</metadata>")
	w.Close()
	pkgs, v, err := latestRPMs(buf.Bytes(), "x86_64")
	if err != nil || v != "1.31.10.1" || pkgs[0].Location.Path != "openresty-1.31.10.1-2.el9.x86_64.rpm" || !strings.Contains(pkgs[1].Location.Path, "3.5.10") {
		t.Fatal(v, pkgs, err)
	}
	if _, _, err = latestRPMs(buf.Bytes(), "aarch64"); err == nil {
		t.Fatal("selected incompatible RPMs")
	}
}

type openRestyTransport func(*http.Request) (*http.Response, error)

func (f openRestyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenRestyDailyCheckAndRetention(t *testing.T) {
	f := newFixture(t)
	s := f.core
	dir := s.openRestyDir()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	if _, err := z.Create("runtime/ld.so"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	st := openRestyCheck{Platforms: map[string]openRestyPlatform{}}
	for _, arch := range []string{"amd64", "arm64"} {
		st.Platforms[arch] = openRestyPlatform{Latest: "1.31.10.1", ETag: arch}
		for _, version := range []string{"1.31.8.1", "1.31.9.1", "1.31.10.1"} {
			for _, ext := range []string{"", ".sha256"} {
				content := archive.String()
				if ext != "" {
					content = hash(content)
				}
				if err := os.WriteFile(filepath.Join(dir, "nginx-linux-"+arch+"-openresty-"+version+ext), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := put(s.db, "system", "openresty-runtime-check", st); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}
	client := &http.Client{Transport: openRestyTransport(func(r *http.Request) (*http.Response, error) {
		arch := r.Header.Get("If-None-Match")
		if cpu := expected[arch]; cpu == "" || r.URL.String() != openRestyRepo+cpu+"/repodata/repomd.xml" {
			t.Fatal("unexpected request", arch, r.URL)
		}
		delete(expected, arch)
		return &http.Response{StatusCode: 304, Body: http.NoBody}, nil
	})}
	if err := s.syncOpenResty(client); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 0 {
		t.Fatalf("missing architecture checks: %v", expected)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 8 {
		t.Fatal(entries, err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "1.31.8.1") {
			t.Fatal(e)
		}
	}
	if st, err = s.startOpenRestyCheck(false); err != nil || st.Running || time.Since(st.CheckedAt) > time.Minute {
		t.Fatal(st, err)
	}
	s.openRestyRunning.Store(true)
	f.call("POST", "/api/nginx/openresty/check", nil, 200, "", &st)
	if !st.Running {
		t.Fatal(st)
	}
	s.openRestyRunning.Store(false)
	client.Transport = openRestyTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("bad"))}, nil
	})
	if err = s.syncOpenResty(client); err != nil {
		t.Fatal(err)
	}
	st, err = s.openRestyStatus()
	if err != nil || st.Platforms["amd64"].Error == "" || st.Platforms["amd64"].Latest != "1.31.10.1" {
		t.Fatal(st, err)
	}
	if _, _, err = repoGet(t.Context(), client, openRestyRepo, "", strings.Repeat("1", 64), 100); err == nil {
		t.Fatal("accepted invalid digest")
	}
}
