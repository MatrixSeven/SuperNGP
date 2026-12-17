package worker

import (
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
	s := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{{ID: "demo", Enabled: true, HTTPPort: port, Domains: []string{"app.test", "other.test"}, Routes: []protocol.Route{{Path: "/", Target: srv.URL}}}}}
	if err := native.Apply(s); err != nil {
		t.Fatal(err)
	}
	id := &identity{Nginx: native.Binary}
	start := time.Now()
	r, err := native.switchNginx(dir, id, filepath.Join(dest, "nginx"), strings.TrimPrefix(filepath.Base(archive), "nginx-linux-"+runtime.GOARCH+"-"))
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
	if _, err = r.switchNginx(dir, id, id.PreviousNginx, ""); err != nil {
		t.Fatal(err)
	}
	check("app.test", 200)
}
