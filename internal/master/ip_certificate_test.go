package master

import (
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestIPAddressCertificateRenewalWindow(t *testing.T) {
	f := newFixture(t)
	node := f.joined("IP ingress")
	reportCaps(t, f, node, protocol.HTTP01Capability)
	ip := "203.0.113.18"
	chain, key := pair(t, ip)
	var imported certRecord
	f.call("POST", "/api/certificates", map[string]string{"chainPem": chain, "keyPem": key}, 200, "", &imported)
	if len(imported.Domains) != 1 || imported.Domains[0] != ip {
		t.Fatal("an imported IP SAN was not detected")
	}

	site := f.site(node.NodeID, "ip-site", 8080)
	site.Domains = []string{ip}
	site.HTTPSPort, site.CertificateID = 8443, imported.ID
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	issue := "/api/services/" + site.ID + "/issue-certificate"
	args := map[string]any{"email": "admin@example.test", "challenge": "http-01", "staging": true}
	f.call("POST", issue, args, 409, "", nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID, Version: "fixture",
		Capabilities: []string{protocol.HTTP01Capability, protocol.IPCertificateCapability}}, 200, node.Token, nil)
	f.publish(node.NodeID)
	var managed certRecord
	f.call("POST", issue, args, 200, "", &managed)
	job, err := nextHTTPJob(f.core.db, node.NodeID)
	if err != nil || job == nil || job.CertificateID != managed.ID {
		t.Fatalf("IP issuance not assigned: %v", err)
	}
	jobPath := protocol.CertificatePath + job.ID + "/result"
	badChain, badKey := pair(t, "wrong.example.test")
	if err := validateIssuedMaterial(http01Job{CertificateJob: *job}, protocol.CertificateResult{ChainPEM: badChain, KeyPEM: badKey}); err == nil {
		t.Fatal("accepted a DNS SAN in place of the requested IP")
	}
	f.call("POST", jobPath, protocol.CertificateResult{NodeID: node.NodeID, ChainPEM: chain, KeyPEM: key}, 200, node.Token, nil)
	active, err := load[protocol.Site](f.core.db, "site", site.ID)
	if err != nil || active.CertificateID != managed.ID {
		t.Fatalf("issued IP certificate was not attached: %v", err)
	}
	stored, err := load[certRecord](f.core.db, "certificate", managed.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.LastAttempt = time.Now().Add(-3 * time.Hour)
	for _, tc := range []struct {
		remaining time.Duration
		wantJob   bool
	}{{100 * time.Hour, false}, {47 * time.Hour, true}} {
		stored.ExpiresAt = time.Now().Add(tc.remaining)
		if err := put(f.core.db, "certificate", managed.ID, stored); err != nil {
			t.Fatal(err)
		}
		f.core.maintenance(false)
		renewal, err := nextHTTPJob(f.core.db, node.NodeID)
		if err != nil || (renewal != nil) != tc.wantJob {
			t.Fatalf("%v remaining: unexpected renewal job state (%v)", tc.remaining, err)
		}
		if renewal != nil && (renewal.ID == job.ID || renewal.PreviousChainPEM != chain) {
			t.Fatal("renewal did not reference the issued IP certificate")
		}
	}
}
