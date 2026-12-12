package master

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/certificates"
)

func TestDNSCleanupPersistsAndRetries(t *testing.T) {
	dir := t.TempDir()
	s := continuityServer(t, dir)
	provider := "alidns"
	credentials := map[string]string{"accessKeyId": "fixture-identity", "accessKeySecret": "never-print-this"}
	domain := domainAccount{ID: id(), Provider: provider, Credentials: credentials}
	if err := put(s.db, "domain", domain.ID, domain); err != nil {
		t.Fatal(err)
	}
	cert := certRecord{ID: id(), DomainID: domain.ID}
	proof := certificates.DNSCleanup{Zone: "example.test", Name: "_acme-challenge", ValueHash: hash("test-proof")}
	journal := s.dnsJournal(cert, provider)
	if err := journal(proof, false); err != nil {
		t.Fatal(err)
	}
	proof.RecordID = "id-001"
	if err := journal(proof, false); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.db.QueryRow("SELECT body FROM objects WHERE kind=?", dnsCleanupKind).Scan(&raw); err != nil || strings.Contains(raw, "fixture-identity") || strings.Contains(raw, "never-print") || strings.Contains(raw, "test-proof") {
		t.Fatal("invalid cleanup journal")
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = continuityServer(t, dir)
	count := func(want int) {
		t.Helper()
		pending, err := list[pendingDNSCleanup](s.db, dnsCleanupKind)
		if err != nil || len(pending) != want {
			t.Fatalf("pending %d err=%v", len(pending), err)
		}
	}
	var calls int
	cleanup := func(ctx context.Context, p string, c map[string]string, r certificates.DNSCleanup) error {
		calls++
		if _, ok := ctx.Deadline(); !ok || p != provider || c["accessKeyId"] != credentials["accessKeyId"] || r != proof {
			t.Fatal("cleanup did not match")
		}
		if calls == 1 {
			return errors.New("never-print-this")
		}
		return nil
	}
	count(1)
	s.issuing = map[string]bool{cert.ID: true}
	if err := s.retryDNSCleanup(cleanup); err != nil || calls != 0 {
		t.Fatal("cleaned active validation")
	}
	delete(s.issuing, cert.ID)
	if err := s.retryDNSCleanup(cleanup); err != nil || calls != 1 {
		t.Fatal(err)
	}
	count(1)
	if err := s.db.QueryRow("SELECT body FROM notices LIMIT 1").Scan(&raw); err != nil || strings.Contains(raw, "never-print") {
		t.Fatal("unredacted cleanup error")
	}
	if err := s.retryDNSCleanup(cleanup); err != nil || calls != 2 {
		t.Fatal(err)
	}
	count(0)
	cert.DomainID = ""
	cert.Challenge, cert.DNSProvider, cert.Credentials = "dns-01", provider, credentials
	if err := put(s.db, "certificate", cert.ID, cert); err != nil {
		t.Fatal(err)
	}
	journal = s.dnsJournal(cert, provider)
	if err := journal(proof, false); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("DELETE", "/", nil)
	req.SetPathValue("id", cert.ID)
	if _, err := s.deleteCertificate(nil, req); err == nil {
		t.Fatal("lost credential reference while cleanup pending")
	}
	missing := func(context.Context, string, map[string]string, certificates.DNSCleanup) error {
		return certificates.ErrDNSRecordMissing
	}
	if err := s.retryDNSCleanup(missing); err != nil {
		t.Fatal(err)
	}
	count(1)
	rows, _ := list[pendingDNSCleanup](s.db, dnsCleanupKind)
	item := rows[0]
	item.Created = time.Now().Add(-6 * time.Minute)
	if err := put(s.db, dnsCleanupKind, item.key(), item); err != nil {
		t.Fatal(err)
	}
	if err := s.retryDNSCleanup(missing); err != nil {
		t.Fatal(err)
	}
	count(0)
	if _, err := s.deleteCertificate(nil, req); err != nil {
		t.Fatal(err)
	}
}
