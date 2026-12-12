package master

import (
	"encoding/json"
	"slices"
	"testing"

	"super-ngp/internal/protocol"
)

func TestSwitchCertificatesPublishesOnlyRequestedBindings(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge").NodeID
	otherNode := f.joined("other").NodeID
	newCert := func(name, host string) certRecord {
		chain, key := pair(t, host)
		var cert certRecord
		f.call("POST", "/api/certificates", map[string]string{
			"name": name, "chainPem": chain, "keyPem": key,
		}, 200, "", &cert)
		return cert
	}
	newSite := func(name, host string, port int, cert certRecord) protocol.Site {
		site := f.site(node, name, port)
		site.Domains, site.HTTPSPort, site.CertificateID = []string{host}, 18443, cert.ID
		f.call("PUT", "/api/services/"+site.ID, site, 200, "", &site)
		return site
	}
	oldExact := newCert("Old exact", "app.switch.test")
	oldWildcard := newCert("Old wildcard", "*.switch.test")
	newWildcard := newCert("New wildcard", "*.switch.test")
	probeAlias := newCert("Exact probe", "ngp-check.switch.test")
	app := newSite("app", "app.switch.test", 18101, oldExact)
	wildcard := newSite("wildcard", "*.switch.test", 18101, oldWildcard)
	sibling := newSite("sibling", "sibling.switch.test", 18101, newWildcard)
	first := f.publish(node)
	other := f.publish(otherNode)
	currentPEM, err := load[certRecord](f.core.db, "certificate", newWildcard.ID)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := revision(f.core.db, node, first)
	if err != nil {
		t.Fatal(err)
	}
	for i, cert := range stale.Certificates {
		if cert.ID == newWildcard.ID {
			stale.Certificates[i].ChainPEM, stale.Certificates[i].KeyPEM = pair(t, "*.switch.test")
		}
	}
	stored, err := json.Marshal(stale)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.core.db.Exec("UPDATE revisions SET body=? WHERE worker=? AND id=?", stored, node, first); err != nil {
		t.Fatal(err)
	}
	app.Routes[0].Target = "http://127.0.0.1:9099"
	f.call("PUT", "/api/services/"+app.ID, app, 200, "", nil)
	sibling.Routes[0].Target = "http://127.0.0.1:9099"
	f.call("PUT", "/api/services/"+sibling.ID, sibling, 200, "", nil)

	var options struct{ Certificates []certRecord }
	f.call("GET", "/api/services/"+wildcard.ID+"/certificate-options", nil, 200, "", &options)
	if len(options.Certificates) != 2 ||
		!slices.ContainsFunc(options.Certificates, func(cert certRecord) bool { return cert.ID == newWildcard.ID }) {
		t.Fatal("the wildcard menu must include only genuine wildcard certificates")
	}
	for _, cert := range options.Certificates {
		if cert.KeyPEM != "" || cert.ChainPEM != "" {
			t.Fatal("certificate options disclosed PEM")
		}
	}

	batch := struct {
		Bindings []certificateBinding `json:"bindings"`
	}{Bindings: []certificateBinding{
		{ServiceID: app.ID, CertificateID: newWildcard.ID},
		{ServiceID: wildcard.ID, CertificateID: probeAlias.ID},
	}}
	endpoint := "/api/services/switch-certificate"
	f.call("POST", endpoint, batch, 400, "", nil)
	current, err := load[Node](f.core.db, "node", node)
	if err != nil || current.DesiredRevision != first {
		t.Fatal("a failed certificate batch changed the worker revision")
	}
	saved, err := load[protocol.Site](f.core.db, "site", app.ID)
	if err != nil || saved.CertificateID != oldExact.ID {
		t.Fatal("a failed certificate batch changed a draft binding")
	}

	batch.Bindings[1].CertificateID = newWildcard.ID
	var result certificateSwitchResult
	f.call("POST", endpoint, batch, 200, "", &result)
	if result.Updated != 2 || len(result.Revisions) != 1 || result.Revisions[node] <= first {
		t.Fatalf("expected one revision for both bindings, got %+v", result)
	}
	snap, err := revision(f.core.db, node, result.Revisions[node])
	if err != nil || len(snap.Certificates) != 1 || snap.Certificates[0].ID != newWildcard.ID || len(snap.Sites) != 3 {
		t.Fatalf("unexpected snapshot after certificate switch: %v", err)
	}
	if snap.Certificates[0].ChainPEM != currentPEM.ChainPEM || snap.Certificates[0].KeyPEM != currentPEM.KeyPEM {
		t.Fatal("certificate switch retained stale PEM from the previous desired snapshot")
	}
	for _, site := range snap.Sites {
		if site.CertificateID != newWildcard.ID || site.Routes[0].Target == app.Routes[0].Target {
			t.Fatal("certificate switch changed live routes or did not update a binding")
		}
	}
	saved, err = load[protocol.Site](f.core.db, "site", app.ID)
	if err != nil || saved.CertificateID != newWildcard.ID || saved.Routes[0].Target != app.Routes[0].Target {
		t.Fatal("certificate switch overwrote a route draft")
	}
	unrelated, err := load[Node](f.core.db, "node", otherNode)
	if err != nil || unrelated.DesiredRevision != other {
		t.Fatal("an unrelated Worker received a revision")
	}

	var repeated certificateSwitchResult
	f.call("POST", endpoint, batch, 200, "", &repeated)
	if repeated.Updated != 0 || len(repeated.Revisions) != 0 {
		t.Fatal("an unchanged certificate switch created another revision")
	}
	batch.Bindings[0].ExpectedCertificateID = &oldExact.ID
	f.call("POST", endpoint, batch, 409, "", nil)
}
