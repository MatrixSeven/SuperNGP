package certificates

import (
	"context"
	"testing"
)

func TestValidateRecords(t *testing.T) {
	for _, tc := range []struct {
		name, recordType, value, wantName, wantValue string
		invalid                                      bool
	}{
		{"www.Example.com.", "a", "192.0.2.1", "www", "192.0.2.1", false},
		{"@", "AAAA", "2001:0db8::1", "@", "2001:db8::1", false},
		{"节点", "CNAME", "Target.EXAMPLE.net.", "xn--3px729a", "target.example.net", false},
		{"_acme-challenge", "TXT", "proof_value", "_acme-challenge", "proof_value", false},
		{"*", "A", "::1", "", "", true},
		{"www.*", "AAAA", "2001:db8::1", "", "", true},
		{"_bad/name", "TXT", "bad", "", "", true},
	} {
		t.Run(tc.name+"/"+tc.recordType, func(t *testing.T) {
			record, err := validateRecord(DNSRecord{Zone: "Example.COM.", Name: tc.name, Type: tc.recordType, Value: tc.value})
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid record passed validation")
				}
				return
			}
			if err != nil || record.Zone != "example.com" || record.Name != tc.wantName || record.Value != tc.wantValue || record.TTL != 600 {
				t.Fatalf("unexpected record %+v: %v", record, err)
			}
		})
	}
}

func TestRejectMissingChallengeBeforeRegistration(t *testing.T) {
	for _, req := range []Request{
		{Email: "operator@example.com", Domains: []string{"*.example.com"}, Challenge: "http-01"},
		{Email: "operator@example.com", Domains: []string{"example.com"}, Challenge: "http-01"},
		{Email: "operator@example.com", Domains: []string{"example.com"}, Challenge: "dns-01", DNSProvider: "tencentcloud"},
	} {
		if _, _, err := Issue(context.Background(), t.TempDir(), req, nil); err == nil {
			t.Fatalf("invalid challenge accepted: %+v", req)
		}
	}
}
