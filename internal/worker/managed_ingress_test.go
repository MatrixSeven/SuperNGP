package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestManagedExactAliasAcceptsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Dir: filepath.Join(t.TempDir(), "nginx")}
	for _, prefix := range []string{"location = /manifest.json", "location /manifest.json"} {
		body := prefix + ` { alias "` + filepath.ToSlash(path) + `"; }`
		_, mounts, err := checkedIngress(body, "server", localConfig{})
		if err != nil || len(mounts) != 1 {
			t.Fatalf("parse alias: %v (%v)", mounts, err)
		}
		if err = r.checkMounts(mounts); (err == nil) != strings.Contains(prefix, " = ") {
			t.Fatalf("%s: %v", prefix, err)
		}
	}
}

func TestManagedRootCanBeProvisionedLater(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "future-content")
	r := &Runtime{Dir: filepath.Join(t.TempDir(), "nginx")}
	body := `location / { root "` + filepath.ToSlash(missing) + `"; try_files $uri /index.html; }`
	_, mounts, err := checkedIngress(body, "server", localConfig{})
	if err != nil || len(mounts) != 1 {
		t.Fatalf("parse root: %v (%v)", mounts, err)
	}
	if err = r.checkMounts(mounts); err != nil {
		t.Fatalf("missing native root: %v", err)
	}
	if err = r.checkMounts([]staticMount{{Directory: missing}}); err == nil {
		t.Fatal("ordinary static mount accepted missing directory")
	}
	mounts[0].Directory = filepath.Join(filepath.Dir(r.Dir), "missing-private")
	if err = r.checkMounts(mounts); err == nil {
		t.Fatal("missing root exposed private data directory")
	}
}

func TestManagedIngressSnapshot(t *testing.T) {
	custom := &protocol.ManagedIngress{
		Shared: "map $scheme $checked { default off; https on; }",
		HTTP: `location ~ "^/api/[a-z]{1,4}/zip$" {
			proxy_pass http://127.0.0.1:8080;
			proxy_set_header X-Forwarded-Proto $scheme;
			client_max_body_size 100m;
			client_body_buffer_size 256k;
			client_body_timeout 20s;
			sendfile off;
			types { application/wasm wasm; }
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
		strings.Count(conf, "client_body_buffer_size 256k;") != 2 || strings.Count(conf, "client_body_timeout 20s;") != 2 ||
		strings.Count(conf, "types { application/wasm wasm; }") != 2 || strings.Count(conf, "sendfile off;") != 2 ||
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
		{"location / { types { include /etc/nginx/mime.types; } }", "server"},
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

func TestServicePreviewCollectsEveryIngressListener(t *testing.T) {
	site := protocol.Site{ID: "preview", Enabled: true, Domains: []string{"preview.test"}, HTTPPort: 8080, HTTPSPort: 8443, CertificateID: "leaf"}
	site.ManagedIngress = &protocol.ManagedIngress{Shared: "map $scheme $checked { default off; }", HTTP: "return 301 https://$host$request_uri;", HTTPS: "return 204;"}
	for _, local := range []bool{false, true} {
		want := []string{site.ManagedIngress.Shared, site.ManagedIngress.HTTP, site.ManagedIngress.HTTPS}
		if local {
			site.ManagedIngress, site.LocalIngress = nil, "group/front"
			want = []string{"group/http.conf", "front-http.conf", "front-https.conf"}
		}
		snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}, Certificates: []protocol.Certificate{{ID: "leaf"}}}
		full, err := Render(snap, "/revisions/1", 18188, "preview", true)
		if err != nil {
			t.Fatal(err)
		}
		part, err := RenderServiceServers(snap, "/revisions/1", 18188, site.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, snippet := range want {
			if !strings.Contains(full, snippet) || strings.Count(part, snippet) != 1 {
				t.Fatalf("missing or duplicate snippet %q: %s", snippet, part)
			}
		}
		if strings.Count(part, "server_name preview.test;") != 2 {
			t.Fatalf("missing dual listener: %s", part)
		}
	}
}
