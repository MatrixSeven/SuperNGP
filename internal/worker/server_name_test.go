package worker

import (
	"crypto/tls"
	"net"
	"strconv"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestIPHTTPSDefaultAndIPv6Challenge(t *testing.T) {
	site := protocol.Site{
		ID: "ip", Enabled: true, IPv6: true, HTTPPort: 80, HTTPSPort: 443,
		Domains: []string{"203.0.113.18", "2001:db8::18"}, CertificateID: "ipcert",
	}
	snapshot := protocol.Snapshot{
		Revision: 1,
		Sites:    []protocol.Site{site}, Certificates: []protocol.Certificate{{ID: site.CertificateID}},
		Challenges: []protocol.Challenge{
			{Domain: "2001:db8::18", IPv6: true, Token: "token", KeyAuthorization: "token.key"},
		},
	}
	config, err := Render(snapshot, "/revision", 19991, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"listen 443 ssl default_server;", "listen [::]:443 ssl default_server;", "server_name 203.0.113.18 [2001:db8::18];", "location = /.well-known/acme-challenge/token"} {
		if !strings.Contains(config, expected) {
			t.Errorf("missing %q", expected)
		}
	}
}

func TestServerNameRoutingRender(t *testing.T) {
	first := protocol.Site{
		ID: "first", Enabled: true, HTTPPort: 8080, HTTPSPort: 8443, CertificateID: "cert",
		Domains: []string{"first.test"}, ServerNamePatterns: []string{`~^\w+edge.alpha.test$`, `~^prefix\.test$`}, DefaultHTTPS: true,
		ManagedIngress: &protocol.ManagedIngress{HTTP: "return 200;", HTTPS: "return 200;"},
	}
	second := protocol.Site{
		ID: "second", Enabled: true, HTTPSPort: 8443, CertificateID: "cert", IPv6: true,
		Domains: []string{"second.test"}, ServerNamePatterns: []string{`~^node-\d+.beta.test$`, `~^prefix\.test$`},
		ManagedIngress: &protocol.ManagedIngress{HTTPS: "return 200;"},
	}
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{first, second}, Certificates: []protocol.Certificate{{ID: "cert"}}}
	conf, err := Render(snap, "/revisions/1", 19876, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	firstNames := `server_name first.test ~^\w+edge.alpha.test$ ~^prefix\.test$;`
	secondNames := `server_name second.test ~^node-\d+.beta.test$ ~^prefix\.test$;`
	if strings.Count(conf, firstNames) != 2 || strings.Count(conf, secondNames) != 1 || strings.LastIndex(conf, firstNames) > strings.Index(conf, secondNames) {
		t.Fatalf("unexpected regex names or server order:\n%s", conf)
	}
	if strings.Count(conf, "listen 8443 ssl default_server;") != 1 || !strings.Contains(conf, "listen 8443 ssl default_server; \n    "+firstNames) ||
		!strings.Contains(conf, "listen [::]:8443 ssl default_server; ssl_reject_handshake on;") {
		t.Fatalf("unexpected HTTPS default listeners:\n%s", conf)
	}
	if !strings.Contains(conf, "listen 8080 default_server; set $ngp_site ''; return 404;") {
		t.Fatal("setting the TLS default changed the HTTP default")
	}
	snap.Sites[1].DefaultHTTPS = true
	if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
		t.Fatal("accepted two defaults on the same HTTPS port")
	}
	snap.Sites = []protocol.Site{first}
	snap.Sites[0].ManagedIngress = nil
	if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
		t.Fatal("accepted a custom TLS default on an ordinary site")
	}
	snap.Sites[0].DefaultHTTPS = false
	if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
		t.Fatal("accepted regex names on an ordinary site")
	}
}

func TestServerNameRoutingRejectsUnsafeTokens(t *testing.T) {
	site := protocol.Site{
		ID: "first", Enabled: true, HTTPPort: 8080, Domains: []string{"first.test"},
		ManagedIngress: &protocol.ManagedIngress{HTTP: "return 200;"},
	}
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{site}}
	for _, pattern := range []string{
		"", "~", "example.test", "~^a$ another.test", "~^a\ninclude", "~^a\tother", "~^a;include", "~^a{2}$",
		"~^a}$", "~^a#comment", `"~^a$"`, "'~^a$'", `~^$hostname$`, `~^${host}$`, `~^(?<host>a)$`, `~^a\`,
		"~" + strings.Repeat("a", 256),
	} {
		snap.Sites[0].ServerNamePatterns = []string{pattern}
		if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	snap.Sites[0].ServerNamePatterns = make([]string, 33)
	for i := range snap.Sites[0].ServerNamePatterns {
		snap.Sites[0].ServerNamePatterns[i] = `~^a$`
	}
	if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
		t.Fatal("accepted too many regex names")
	}
	snap.Sites[0].ServerNamePatterns = nil
	snap.Sites[0].DefaultHTTPS = true
	if _, err := Render(snap, "/revisions/1", 19876, "test", false); err == nil {
		t.Fatal("accepted a TLS default without a TLS listener")
	}
}

func TestRealServerNameRouting(t *testing.T) {
	r, _ := testRuntime(t)
	httpPort, httpsPort := testPort(t), testPort(t)
	firstCert := testCert(t, "first.test")
	secondCert := testCert(t, "second.test")
	secondCert.ID = "cert-second"
	first := protocol.Site{
		ID: "first", Enabled: true, HTTPPort: httpPort, HTTPSPort: httpsPort, CertificateID: firstCert.ID,
		Domains: []string{"first.test"}, ServerNamePatterns: []string{`~^\w+edge.alpha.test$`, `~^overlap\.test$`}, DefaultHTTPS: true,
		ManagedIngress: &protocol.ManagedIngress{HTTP: "return 200 first;", HTTPS: "return 200 first;"},
	}
	second := protocol.Site{
		ID: "second", Enabled: true, HTTPPort: httpPort, HTTPSPort: httpsPort, CertificateID: secondCert.ID,
		Domains: []string{"second.test", "exactedge.alpha.test"}, ServerNamePatterns: []string{`~^node-\d+.beta.test$`, `~^overlap\.test$`},
		ManagedIngress: &protocol.ManagedIngress{HTTP: "return 200 second;", HTTPS: "return 200 second;"},
	}
	snap := protocol.Snapshot{Revision: 1, Sites: []protocol.Site{first, second}, Certificates: []protocol.Certificate{firstCert, secondCert}}
	if err := r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	for _, record := range []struct{ host, want string }{
		{"abc_edge.alpha.test", "first"}, {"node-123.beta.test", "second"}, {"overlap.test", "first"}, {"exactedge.alpha.test", "second"},
	} {
		for scheme, port := range map[string]int{"http": httpPort, "https": httpsPort} {
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			if code, body := localRequest(t, "GET", scheme, addr, record.host, "/", nil); code != 200 || body != record.want {
				t.Fatalf("%s %s: %d %s, want %s", scheme, record.host, code, body, record.want)
			}
		}
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(httpsPort))
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true}) // Check the generated default certificate without SNI.
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if leaf := conn.ConnectionState().PeerCertificates[0]; leaf.Subject.CommonName != "first.test" {
		t.Fatalf("default TLS certificate: %s", leaf.Subject.CommonName)
	}
}
