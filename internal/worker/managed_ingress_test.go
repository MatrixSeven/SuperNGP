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

func TestManagedIngressPreservesGRPCRoute(t *testing.T) {
	const upstream = `upstream etcd { server 127.0.0.1:52379; }`
	if config, _, err := checkedIngress(upstream, "http", localConfig{OS: "linux"}); err != nil || config != upstream {
		t.Fatalf("managed gRPC upstream: %v", err)
	}
	const source = `
underscores_in_headers on;
client_header_buffer_size 8k;
error_page 404 /404.html;
location /etcdserverpb. {
    grpc_pass grpc://etcd;
    grpc_read_timeout 300s;
}`
	config, _, err := checkedIngress(source, "server", localConfig{OS: "linux"})
	if err != nil || config != source {
		t.Fatalf("managed gRPC configuration: %v", err)
	}
	site := protocol.Site{ManagedIngress: &protocol.ManagedIngress{HTTPS: source}}
	if got := RouteKinds(site); len(got) != 1 || got[0] != "proxy" {
		t.Fatalf("gRPC route kinds: %v", got)
	}
}

func TestManagedIngressRejectsUnmanagedFilesAndListeners(t *testing.T) {
	for _, input := range []struct{ text, scope string }{
		{"include /etc/nginx/nginx.conf;", "server"},
		{"map $host $managed { include /etc/nginx/nginx.conf; }", "http"},
		{"listen 8080;", "server"},
		{"location / { access_log /tmp/out arbitrary; }", "server"},
		{"location / { proxy_pass http://127.0.0.1:8080; ", "server"},
		{"location / { grpc_pass grpc://unix:/tmp/grpc.sock; }", "server"},
		{"upstream etcd { server unix:/tmp/grpc.sock; }", "http"},
		{"upstream etcd { include /etc/nginx/servers; }", "http"},
	} {
		if _, _, err := checkedIngress(input.text, input.scope, localConfig{}); err == nil {
			t.Errorf("accepted %q", input.text)
		}
	}
}
