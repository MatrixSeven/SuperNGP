package worker

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"super-ngp/internal/protocol"
)

func TestRealDomainStateLeavesSiblingsAndWildcardActive(t *testing.T) {
	r, _ := testRuntime(t)
	port := testPort(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	snapshot := protocol.Snapshot{
		Revision: 1,
		Sites: []protocol.Site{
			{ID: "fallback", Enabled: true, HTTPPort: port, Domains: []string{"*.example.test"},
				Routes: []protocol.Route{{Path: "/", Target: backend.URL}}},
			{ID: "app", Enabled: true, HTTPPort: port, Domains: []string{"one.example.test", "two.example.test"},
				DisabledDomains: []string{"one.example.test"}, Routes: []protocol.Route{{Path: "/", Target: backend.URL}}},
		},
	}
	if err := r.Apply(snapshot); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int{"one.example.test": 404, "two.example.test": 204, "other.example.test": 204} {
		if got, _, _ := getSite(t, port, host, "/"); got != want {
			t.Errorf("%s response %d, want %d", host, got, want)
		}
	}
	snapshot.Revision++
	snapshot.Sites[1].DisabledDomains = nil
	if err := r.Apply(snapshot); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := getSite(t, port, "one.example.test", "/"); got != 204 {
		t.Fatalf("re-enabled response %d", got)
	}
}
