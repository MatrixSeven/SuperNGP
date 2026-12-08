package worker

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestLocalIngressProfileRendering(t *testing.T) {
	site := protocol.Site{
		ID: "site", Enabled: true, Domains: []string{"default.localhost"},
		HTTPPort: 80, HTTPSPort: 443, CertificateID: "cert",
		LocalIngress: "npm-v1/default", DefaultHTTP: true,
	}
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site},
		Certificates: []protocol.Certificate{{ID: "cert"}}}
	conf, err := Render(snap, "/revisions/1", 19876, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"http.conf", "default-http.conf", "default-https.conf"} {
		if !strings.Contains(conf, "/managed/ingress/npm-v1/"+path) {
			t.Errorf("profile file %s missing from preview", path)
		}
	}
	if strings.Count(conf, "80 default_server") != 1 {
		t.Fatal("the imported HTTP default must replace the generated default")
	}
	for _, ref := range []string{"../default", "npm-v1/../default", "npm-v1/default;"} {
		snap.Sites[0].LocalIngress = ref
		if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
			t.Errorf("accepted invalid profile %q", ref)
		}
	}
}
