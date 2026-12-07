package master

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestMigrationHealthValidation(t *testing.T) {
	site := protocol.Site{ID: "site", Name: "site", Routes: []protocol.Route{{Path: "/api/"}}}
	valid := migrationHealthCheck{http.MethodGet, "/api/health/", "200-299, 401"}
	validate := func(rule migrationHealthCheck) error {
		_, err := siteMigrationProbes(site, &rule)
		return err
	}
	if e := validate(valid); e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"POST", "OPTIONS", ""} {
		c := valid
		c.Method = method
		if validate(c) == nil {
			t.Errorf("accepted method %q", method)
		}
	}
	for _, path := range []string{"https://external.test/api", "//external.test/api", "/not-proxied", "/api/../other", "/api/a%2fb", "/api/a?b=c", "/api/#fragment", "/api/has space", "/api/\\escape"} {
		c := valid
		c.Path = path
		if validate(c) == nil {
			t.Errorf("accepted path %q", path)
		}
	}
	for _, status := range []string{"0", "*", "", "200-599", "500", "200,", "401-400", "20x", "200--299"} {
		c := valid
		c.ExpectedStatus = status
		if validate(c) == nil {
			t.Errorf("accepted statuses %q", status)
		}
	}
	if err := validateHealthChecks(map[string]migrationHealthCheck{"site": valid}, nil, protocol.Snapshot{Sites: []protocol.Site{site}}); err == nil {
		t.Fatal("accepted non-moving site")
	}
}

func TestMigrationCheckChangesInvalidateConcurrentProbes(t *testing.T) {
	f := newFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "protected.test:") {
			t.Errorf("lost virtual host: %s", r.Host)
		}
		switch r.URL.Path {
		case "/blocked":
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(204)
		case "/protected":
			if r.Method != http.MethodGet {
				w.WriteHeader(405)
				return
			}
			w.WriteHeader(401)
		default:
			w.WriteHeader(405)
		}
	}))
	defer entry.Close()
	defer close(release)
	_, portText, _ := net.SplitHostPort(entry.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	a, b := f.joined("src"), f.joined("dst")
	site := f.site(a.NodeID, "protected", port)
	f.publish(a.NodeID)
	rule := migrationHealthCheck{http.MethodGet, "/protected", "200-299,401"}
	var m migration
	f.call("POST", "/api/migrations", map[string]any{"sourceId": a.NodeID, "targetId": b.NodeID, "allowLocalUpstreams": true, "healthChecks": map[string]any{site.ID: rule}}, 200, "", &m)
	path := "/api/migrations/" + m.ID
	// The release smoke test obtains this receipt from a live Worker and Nginx.
	dst, err := load[Node](f.core.db, "node", b.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	dst.AppliedRevision = m.TargetRevision
	dst.LastSeen = time.Now()
	if err = put(f.core.db, "node", dst.ID, dst); err != nil {
		t.Fatal(err)
	}
	f.call("POST", path+"/verify", nil, 200, "", &m)
	if len(m.Probes) != 1 || !strings.Contains(m.Probes[0], "HTTP 401") {
		t.Fatalf("wrong verification record: %v", m.Probes)
	}
	edit := func(checks map[string]migrationHealthCheck, version uint64, want int) {
		f.call("PUT", path+"/health-checks", map[string]any{"healthChecks": checks, "probeVersion": version}, want, "", nil)
	}
	readBack := func() migration {
		got, err := load[migration](f.core.db, "migration", m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Reset to the legacy per-route pass, and prove its failure closes the commit gate.
	dst.LastSeen = time.Now().Add(-3 * time.Minute)
	if err = put(f.core.db, "node", dst.ID, dst); err != nil {
		t.Fatal(err)
	}
	f.call("POST", path+"/verify", nil, 409, "", nil)
	dst.LastSeen = time.Now()
	if err = put(f.core.db, "node", dst.ID, dst); err != nil {
		t.Fatal(err)
	}
	f.call("POST", path+"/commit", nil, 409, "", nil)
	edit(map[string]migrationHealthCheck{}, readBack().ProbeVersion, 200)
	f.call("POST", path+"/commit", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 409, "", nil)
	m = readBack()
	if m.Status != "staged" || !strings.Contains(m.LastError, "405") {
		t.Fatal(m.LastError)
	}
	edit(map[string]migrationHealthCheck{site.ID: {http.MethodHead, "/blocked", "204"}}, m.ProbeVersion, 200)
	verified := make(chan int, 1)
	go func() {
		resp, err := f.client.Post(f.server.URL+path+"/verify", "application/json", nil)
		if err != nil {
			verified <- 0
			return
		}
		resp.Body.Close()
		verified <- resp.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("probe never reached destination")
	}
	m = readBack()
	f.call("POST", path+"/commit", nil, 409, "", nil)
	edit(map[string]migrationHealthCheck{site.ID: rule}, m.ProbeVersion, 200)
	edit(map[string]migrationHealthCheck{}, m.ProbeVersion, 409)
	// Release the probe while keeping the deferred channel close safe.
	release <- struct{}{}
	if code := <-verified; code != 409 {
		t.Fatalf("obsolete probe returned %d", code)
	}
	f.call("POST", path+"/commit", nil, 409, "", nil)
	f.call("POST", path+"/verify", nil, 200, "", nil)
	f.call("POST", path+"/commit", nil, 200, "", nil)
	edit(map[string]migrationHealthCheck{}, readBack().ProbeVersion, 409)
}
