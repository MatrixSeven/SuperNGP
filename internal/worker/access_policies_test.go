package worker

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestRealAccessPolicySitePathAndACME(t *testing.T) {
	r, _ := testRuntime(t)
	port := testPort(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "upstream")
	}))
	defer upstream.Close()
	site := protocol.Site{
		ID: "protected", Name: "protected", Domains: []string{"policy.example.test"}, Enabled: true,
		HTTPPort: port, AccessPolicyID: "company", Routes: []protocol.Route{
			{Path: "/", Target: upstream.URL},
			{Path: "/admin/", Target: upstream.URL, AccessPolicyID: "ops"},
		},
	}
	snapshot := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}, AccessPolicies: []protocol.AccessPolicy{
		{ID: "company", Name: "公司出口", Mode: "allow_only", Entries: []protocol.AccessEntry{{CIDR: "127.0.0.2"}}},
		{ID: "ops", Name: "运维出口", Mode: "allow_only", Entries: []protocol.AccessEntry{{CIDR: "127.0.0.3"}}},
	}}
	r.state.BindIP = "127.0.0.71"
	if err := r.Apply(snapshot); err != nil {
		t.Fatal(err)
	}
	check := func(source, path string, want int, expected string) {
		t.Helper()
		dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}}
		client := &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true}, Timeout: 3 * time.Second}
		req, err := http.NewRequest("GET", "http://"+net.JoinHostPort(r.state.BindIP, strconv.Itoa(port))+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = site.Domains[0]
		deadline := time.Now().Add(2 * time.Second)
		for {
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			response, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err == nil && res.StatusCode == want && (expected == "" || string(response) == expected) {
				return
			}
			// New connections can briefly reach either generation during a reload.
			if time.Now().After(deadline) {
				t.Fatalf("%s %s got %d %q, want %d %q (%v)", source, path, res.StatusCode, response, want, expected, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	check("127.0.0.2", "/", 200, "upstream")
	check("127.0.0.3", "/", 403, "")
	check("127.0.0.2", "/admin/", 403, "")
	check("127.0.0.3", "/admin/", 200, "upstream")
	// Remap only the generated listen port so the exact challenge location can
	// run with the same Nginx access phases as production under an unprivileged user.
	snapshot.Revision++
	snapshot.Sites[0].HTTPPort = 80
	snapshot.Challenges = []protocol.Challenge{{Domain: site.Domains[0], Token: "token_valid", KeyAuthorization: "token_valid.challenge-value"}}
	const name = "challenge-fixture"
	dir := filepath.Join(r.Dir, "revisions", name)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg, err := render(snapshot, dir, r.state.Port, r.state.Instance, r.stub, r.local())
	if err != nil {
		t.Fatal(err)
	}
	from := "listen " + net.JoinHostPort(r.state.BindIP, "80")
	if strings.Count(cfg, from+";") != 1 {
		t.Fatal("expected one guarded ACME listener")
	}
	to := "listen " + net.JoinHostPort(r.state.BindIP, strconv.Itoa(port))
	cfg = strings.NewReplacer(from+";", to+";", from+" default_server;", to+" default_server;").Replace(cfg)
	if err := os.WriteFile(filepath.Join(dir, "nginx.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.invoke(filepath.Join(dir, "nginx.conf"), "-t"); err != nil {
		t.Fatal(err)
	}
	if err := r.activate(name, snapshot.Revision); err != nil {
		t.Fatal(err)
	}
	check("127.0.0.4", "/.well-known/acme-challenge/token_valid", 200, "token_valid.challenge-value")
	check("127.0.0.4", "/.well-known/acme-challenge/unrelated", 403, "")
}
