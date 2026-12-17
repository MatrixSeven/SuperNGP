package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNginxPackageMatchesExactPlatform(t *testing.T) {
	for _, tc := range []struct{ os, arch, release, want string }{
		{"linux", "amd64", "ID=debian\nVERSION_ID=\"13\"", "debian-13-amd64.deb"},
		{"linux", "arm64", "VERSION_ID='13'\nID=debian", "debian-13-arm64.deb"},
		{"linux", "arm", "ID=debian\nVERSION_ID=13", ""},
		{"linux", "amd64", "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=13", ""},
		{"linux", "amd64", "ID=debian\nVERSION_ID=12", ""},
		{"windows", "amd64", "", "windows.zip"},
		{"windows", "arm64", "", "windows.zip"},
	} {
		if got := nginxPackage(tc.os, tc.arch, []byte(tc.release)); got != tc.want {
			t.Fatalf("%+v got %q", tc, got)
		}
	}
}

func TestMasterNginxRequiresHTTPSAndSHA(t *testing.T) {
	data := []byte("example-payload")
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		name, header, pkg, want string
		code                    int
	}{
		{"missing", "", "debian-13-amd64.deb", "SHA-256", 200},
		{"mismatch", strings.Repeat("0", 64), "debian-13-amd64.deb", "SHA-256 mismatch", 200},
		{"official Windows digest", good, "windows.zip", "pinned official", 200},
		{"unavailable", "", "debian-13-amd64.deb", "404", 404},
		{"redirect", "", "debian-13-amd64.deb", "302", 302},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/prefix/api/bootstrap/nginx/"+tc.pkg || r.Header.Get("Authorization") != "Bearer ticket" {
					t.Error("wrong request")
				}
				w.Header().Set("X-NGP-SHA256", tc.header)
				if tc.code == 302 {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write(data)
			}))
			defer server.Close()
			dest := filepath.Join(t.TempDir(), "nginx")
			err := installMasterNginx(context.Background(), LocalOptions{Master: server.URL + "/prefix", Token: "ticket"}, tc.pkg, dest, server.Client().Transport)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wrong result: %v", err)
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("installed rejected package")
			}
		})
	}
	httpServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("sent download to HTTP") }))
	defer httpServer.Close()
	if e := installMasterNginx(context.Background(), LocalOptions{Master: httpServer.URL, Token: "ticket"}, "debian-13-amd64.deb", t.TempDir(), nil); e == nil {
		t.Fatal("HTTP accepted")
	}
	resp := &http.Response{Body: io.NopCloser(bytes.NewReader(data)), ContentLength: maxNginxPackage + 1}
	if _, err := copyNginxPackage(resp, io.Discard, good); err == nil {
		t.Fatal("oversized download accepted")
	}
}

func TestMasterNginxExtractsVerifiedPackage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Debian extraction fixture")
	}
	pkg := []byte("fixture package content")
	dir := t.TempDir()
	if pathname := os.Getenv("NGP_TEST_BOOTSTRAP_DEB"); pathname != "" {
		var err error
		pkg, err = os.ReadFile(pathname)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		bin := filepath.Join(dir, "dpkg-deb")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\ntest \"$1\" = -x\ngrep -q 'fixture package content' \"$2\"\nmkdir -p \"$3/usr/sbin\"\nprintf '#!/bin/sh\\necho nginx version: nginx/1.0\\n' > \"$3/usr/sbin/nginx\"\nchmod 700 \"$3/usr/sbin/nginx\""), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	}
	sum := sha256.Sum256(pkg)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ticket" {
			http.Error(w, "forbidden", 403)
			return
		}
		w.Header().Set("X-NGP-SHA256", hex.EncodeToString(sum[:]))
		_, _ = w.Write(pkg)
	}))
	defer srv.Close()
	dest := filepath.Join(dir, "runtime", "nginx")
	if err := installMasterNginx(context.Background(), LocalOptions{Master: srv.URL, Token: "ticket"}, "debian-13-amd64.deb", dest, srv.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dest); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("missing private executable: %v", err)
	}
}

func TestStandardNginxBootstrap(t *testing.T) {
	content := []byte("verified nginx")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	for _, code := range []int{200, 404, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/bootstrap/nginx/nginx-linux-"+runtime.GOARCH || r.Header.Get("Authorization") != "Bearer ticket" {
					t.Error("wrong package request")
				}
				w.Header().Set("X-NGP-SHA256", digest)
				w.WriteHeader(code)
				_, _ = w.Write(content)
			}))
			defer server.Close()
			opts := LocalOptions{Master: server.URL, Token: "ticket", DataDir: t.TempDir()}
			path, err := installStandardNginx(t.Context(), opts, server.Client().Transport)
			if code != 200 {
				if err == nil || errors.Is(err, os.ErrNotExist) != (code == 404) {
					t.Fatalf("only 404 should use the local fallback: %v", err)
				}
				return
			}
			b, e := os.ReadFile(path)
			if err != nil || e != nil || !bytes.Equal(b, content) || nginxReleaseID(path) != "nginx-"+digest {
				t.Fatalf("standard package install failed: %v %v", err, e)
			}
		})
	}
}
