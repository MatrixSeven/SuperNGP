package worker

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"super-ngp/internal/protocol"
)

func TestRealExactRouteAndUpstreamHost(t *testing.T) {
	r, _ := testRuntime(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, req.Host)
	}))
	defer upstream.Close()
	port := testPort(t)
	site := protocol.Site{ID: "routes", Enabled: true, HTTPPort: port, Domains: []string{"routes.test"}, Routes: []protocol.Route{
		{Path: "/api", Target: upstream.URL},
		{Path: "/api", Match: "exact", Target: upstream.URL, ProxyHost: "internal.test:8080"},
	}}
	snapshot := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}}
	if err := r.Apply(snapshot); err != nil {
		t.Fatal(err)
	}
	for path, host := range map[string]string{"/api": "internal.test:8080", "/api/items": "routes.test"} {
		if status, body, _ := getSite(t, port, "routes.test", path); status != 200 || body != host {
			t.Errorf("%s returned %d %q, expected %q", path, status, body, host)
		}
	}
	site.Routes[1].ProxyHost = "bad/path"
	snapshot.Revision++
	if err := r.Apply(snapshot); err == nil {
		t.Fatal("invalid upstream Host passed configuration check")
	}
	if status, body, _ := getSite(t, port, "routes.test", "/api"); status != 200 || body != "internal.test:8080" {
		t.Fatalf("bad config changed the previous active site: %d %q", status, body)
	}
}
