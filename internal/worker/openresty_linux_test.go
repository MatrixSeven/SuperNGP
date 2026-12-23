package worker

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestOpenRestyRejectsOtherArchitectureBeforeDownload(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	target := "arm64"
	if runtime.GOARCH == target {
		target = "amd64"
	}
	digest := strings.Repeat("a", 64)
	rel := protocol.Release{ID: "nginx-" + digest, Version: "openresty-1.2.3.4", OS: "linux", Arch: target, SHA256: digest, Size: 1}
	rel.Sign(key)
	client := newAPI(identity{ReleasePublicKey: base64.StdEncoding.EncodeToString(pub)})
	if err := client.downloadNginx(t.Context(), rel, filepath.Join(t.TempDir(), "nginx")); err == nil || !strings.Contains(err.Error(), "机器平台") {
		t.Fatalf("expected platform rejection, got %v", err)
	}
}

func TestOpenRestyDynamicBans(t *testing.T) {
	archive := os.Getenv("NGP_TEST_OPENRESTY")
	if archive == "" {
		t.Skip("set NGP_TEST_OPENRESTY")
	}
	native, dir := testRuntime(t)
	dest, err := nginxInstallPath(dir, "nginx-"+strings.Repeat("1", 64))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := unpackOpenResty(archive, dest); err != nil {
		t.Fatal(err)
	}
	port := testPort(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "OK") }))
	defer srv.Close()
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "demo", Enabled: true, HTTPPort: port, Domains: []string{"app.test", "other.test", "smoke.example.test"}, Routes: []protocol.Route{{Path: "/", Target: srv.URL}}}}}
	if err := native.Apply(s); err != nil {
		t.Fatal(err)
	}
	id := &identity{Nginx: native.Binary}
	start := time.Now()
	r, err := native.switchNginx(dir, id, filepath.Join(dest, "nginx"), strings.TrimPrefix(filepath.Base(archive), "nginx-linux-"+runtime.GOARCH+"-"), &s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, ok := r.actual(); ok {
			_ = r.invoke("entry.conf", "-s", "quit")
		}
	}()
	t.Log("switch elapsed", time.Since(start))
	check := func(host string, status int) {
		t.Helper()
		got, _, _ := getSite(t, port, host, "/")
		if got != status {
			t.Fatalf("%s got %d, want %d", host, got, status)
		}
	}
	workers := func() string {
		pid, err := r.nginxMasterPID()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile("/proc/" + pid + "/task/" + pid + "/children")
		if err != nil || len(b) == 0 {
			t.Fatal("workers", err)
		}
		return pid + ":" + string(b)
	}
	before := workers()
	check("smoke.example.test", 200)
	check("app.test", 200)
	b := protocol.DynamicBans{Rules: []protocol.DynamicBan{{BlockedSource: protocol.BlockedSource{ID: "a", CIDR: "127.0.0.1/32", SiteID: "demo", Domain: "app.test"}, Until: time.Now().Unix() + 28800}}}
	update := func(data protocol.DynamicBans) {
		t.Helper()
		if err := r.syncBans(&data); err != nil {
			t.Fatal(err)
		}
	}
	update(b)
	check("app.test", 403)
	check("other.test", 200)
	update(protocol.DynamicBans{})
	check("app.test", 200)
	b.Rules[0].Domain = ""
	b.Rules[0].SiteID = ""
	b.Exempt = []string{"demo/other.test"}
	b.Rules[0].Until = time.Now().Unix() + 2
	update(b)
	check("app.test", 403)
	check("other.test", 200)
	time.Sleep(2200 * time.Millisecond)
	check("app.test", 200)
	if after := workers(); before != after {
		t.Fatalf("unexpected reload %q => %q", before, after)
	}
	b.Rules[0].Until = time.Now().Unix() + 28800
	update(b)
	s.Revision++
	if err := r.Apply(s); err != nil {
		t.Fatal(err)
	}
	check("app.test", 403)
	update(protocol.DynamicBans{})
	check("app.test", 200)
	before = workers()
	apply := func() {
		t.Helper()
		s.Revision++
		if e := r.Apply(s); e != nil {
			t.Fatal(s.Revision, e)
		}
		if got := workers(); got != before {
			t.Fatalf("rule change reloaded nginx %s -> %s", before, got)
		}
	}
	site := &s.Sites[0]
	site.Protection = &protocol.Protection{Blocks: []protocol.MatchRule{{Field: "ua", Match: "contains", Value: "GO-http-CLIENT"}}}
	apply()
	check("app.test", 403)
	site.Protection.Blocks = []protocol.MatchRule{{Field: "path", Match: "prefix", Value: "/deny"}, {Field: "header", Header: "User-Agent", Match: "equals", Value: "go-http-client/1.1"}}
	apply()
	check("app.test", 403)
	site.Protection.Blocks = site.Protection.Blocks[:1]
	apply()
	check("app.test", 200)
	if code, _, _ := getSite(t, port, "app.test", "/deny/test"); code != 403 {
		t.Fatal(code)
	}
	site.Protection = nil
	s.BlockedSources = []protocol.BlockedSource{{ID: "cidr", CIDR: "127.0.0.0/8", Domain: "app.test", SiteID: "demo"}}
	apply()
	check("app.test", 403)
	check("other.test", 200)
	s.BlacklistExemptHosts = []string{"app.test"}
	apply()
	check("app.test", 200)
	s.BlockedSources = nil
	site.IPAccess = &protocol.IPAccess{Mode: "allow", Addresses: []string{"192.0.2.0/24"}}
	apply()
	check("app.test", 403)
	site.IPAccess = nil
	s.AccessPolicies = []protocol.AccessPolicy{{ID: "closed", Name: "closed", Mode: "deny_only", Entries: []protocol.AccessEntry{{CIDR: "127.0.0.1"}}}}
	site.Routes[0].AccessPolicyID = "closed"
	apply()
	check("app.test", 403)
	site.Routes[0].AccessPolicyID = ""
	s.AccessPolicies = nil
	geo := func(data string, want int) {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		r.fetchNetwork = func(_, dst string) error { return os.WriteFile(dst, []byte(data), 0600) }
		site.Protection = &protocol.Protection{Lists: []protocol.NetworkRef{{ID: "china", Digest: digest}}}
		apply()
		check("app.test", want)
	}
	geo("127.0.0.0/8 1;\n::1/128 1;\n", 403)
	geo("0.0.0.0/1 1;\n128.0.0.0/1 1;\n::/1 1;\n8000::/1 1;\n127.0.0.0/8 0;\n", 200)
	site.Protection = nil
	apply()
	check("app.test", 200)
	if path := os.Getenv("NGP_TEST_LIVE_GEO"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		geo(string(b), 200)
		t.Log("geo bytes", len(b), "elapsed", time.Since(start))
		site.Protection = nil
		apply()
	}
	t.Log("live rules passed without reload", before)
	if _, err = r.switchNginx(dir, id, id.PreviousNginx, "", nil); err != nil {
		t.Fatal(err)
	}
	check("app.test", 200)
}
