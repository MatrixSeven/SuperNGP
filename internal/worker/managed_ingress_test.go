package worker

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestManagedIngressSnapshot(t *testing.T) {
	custom := &protocol.ManagedIngress{
		Shared: "map $scheme $checked { default off; https on; }",
		HTTP: `location ~ "^/api/[a-z]{1,4}/zip$" {
			proxy_pass http://127.0.0.1:8080;
			proxy_set_header X-Forwarded-Proto $scheme;
			client_max_body_size 100m;
		}
		location / { return 404; }`,
	}
	snap := protocol.Snapshot{Revision: 3, Sites: []protocol.Site{
		{ID: "first", Domains: []string{"first.test"}, HTTPPort: 8080, Enabled: true, ManagedIngress: custom},
		{ID: "second", Domains: []string{"second.test"}, HTTPPort: 8080, Enabled: true, ManagedIngress: custom},
	}}
	conf, err := Render(snap, "/revisions/3", 19876, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(conf, custom.Shared) != 1 || strings.Count(conf, "client_max_body_size 100m;") != 2 ||
		!strings.Contains(conf, "proxy_set_header X-Forwarded-Proto $scheme;") {
		t.Fatal("expected shared settings once and the managed route for both sites")
	}
}

func TestManagedIngressRejectsUnmanagedFilesAndListeners(t *testing.T) {
	for _, input := range []struct{ text, scope string }{
		{"include /etc/nginx/nginx.conf;", "server"},
		{"map $host $managed { include /etc/nginx/nginx.conf; }", "http"},
		{"listen 8080;", "server"},
		{"location / { access_log /tmp/out arbitrary; }", "server"},
		{"location / { proxy_pass http://127.0.0.1:8080; ", "server"},
	} {
		if _, _, err := checkedIngress(input.text, input.scope, localConfig{}); err == nil {
			t.Errorf("accepted %q", input.text)
		}
	}
}
