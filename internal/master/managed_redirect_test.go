package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestManagedHTTPSRedirect(t *testing.T) {
	draft := protocol.Site{
		ID: "site", Name: "Imported site", Domains: []string{"app.example.com"},
		Enabled: true, HTTPPort: 8080, HTTPSPort: 8443, CertificateID: "certificate",
		RedirectHTTPS: true, RedirectHTTPSStatus: 301,
		ManagedIngress: &protocol.ManagedIngress{HTTPS: "    return 200;"},
	}
	resolved, _, err := resolveSite(nil, draft, "")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.RedirectHTTPS || draft.ManagedIngress.HTTP != "" || resolved.ManagedIngress.HTTPS != draft.ManagedIngress.HTTPS {
		t.Fatalf("redirect resolution modified the saved draft or custom HTTPS configuration")
	}
	config, err := validateRendered(protocol.Snapshot{
		Sites: []protocol.Site{resolved}, Certificates: []protocol.Certificate{{ID: draft.CertificateID}},
		Challenges: []protocol.Challenge{{Domain: "app.example.com", Token: "token", KeyAuthorization: "token.authorization"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"location / { return 301 https://$host:8443$request_uri; }",
		"location = /.well-known/acme-challenge/token",
		"return 200;",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("generated config lacks %q", want)
		}
	}
	draft.ManagedIngress.HTTP = "return 200;"
	if _, _, err := resolveSite(nil, draft, ""); err == nil {
		t.Fatal("automatic redirect must not overwrite a custom HTTP body")
	}
}
