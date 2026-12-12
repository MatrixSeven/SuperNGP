package certificates

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

type cleanupProvider struct {
	records     []DNSRecord
	removed     []string
	removeError error
}

func (p *cleanupProvider) list(context.Context, string) ([]DNSRecord, error) { return p.records, nil }
func (p *cleanupProvider) apply(_ context.Context, record DNSRecord) (DNSRecord, error) {
	record.ID = "issued"
	p.records = append(p.records, record)
	return record, nil
}
func (p *cleanupProvider) remove(_ context.Context, r DNSRecord) error {
	if p.removeError != nil {
		return p.removeError
	}
	p.removed = append(p.removed, r.ID)
	p.records = slices.DeleteFunc(p.records, func(item DNSRecord) bool { return item.ID == r.ID })
	return nil
}
func TestDNSCleanupOwnershipAfterRestart(t *testing.T) {
	txt := DNSRecord{Zone: "example.test", Name: "_acme-challenge", Type: "TXT", Value: "long-unique-challenge"}
	another := txt
	another.ID, another.Value = "keep", "another-validation"
	client := &cleanupProvider{records: []DNSRecord{another}}
	var journal []DNSCleanup
	d := dnsChallenge{ctx: context.Background(), records: map[string]DNSCleanup{}, journal: func(proof DNSCleanup, done bool) error {
		if done {
			t.Fatal("record prematurely removed")
		}
		journal = append(journal, proof)
		return nil
	}}
	if err := d.presentTXT(client, "test", txt); err != nil {
		t.Fatal(err)
	}
	if len(journal) != 2 || journal[0].RecordID != "" || journal[1].RecordID != "issued" {
		t.Fatal("missing create journal")
	}
	data, err := json.Marshal(journal)
	if err != nil || strings.Contains(string(data), txt.Value) {
		t.Fatal("journal leaked challenge")
	}
	// A second client may not claim pre-existing matching records.
	if err := d.presentTXT(client, "another", txt); !errors.Is(err, ErrDNSRecordChanged) {
		t.Fatal(err)
	}
	ctx := context.Background()
	client.removeError = context.DeadlineExceeded
	if err := cleanupTXT(ctx, client, journal[1]); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	client.removeError = nil
	original := client.records[1]
	for _, mutate := range []func(*DNSRecord){
		func(r *DNSRecord) { r.Name = "changed" },
		func(r *DNSRecord) { r.Type = "CNAME" },
		func(r *DNSRecord) { r.Zone = "other.test" },
		func(r *DNSRecord) { r.Value = "manually-changed" },
	} {
		client.records[1] = original
		mutate(&client.records[1])
		if err := cleanupTXT(ctx, client, journal[1]); !errors.Is(err, ErrDNSRecordChanged) {
			t.Fatalf("unexpected cleanup %v", err)
		}
	}
	client.records[1] = original
	duplicate := original
	duplicate.ID = "duplicate"
	client.records = append(client.records, duplicate)
	if err := cleanupTXT(ctx, client, journal[0]); !errors.Is(err, ErrDNSRecordChanged) {
		t.Fatal("ambiguous intent claimed ownership")
	}
	if len(client.removed) != 0 {
		t.Fatal(client.removed)
	}
	if err := cleanupTXT(ctx, client, journal[1]); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.removed, []string{"issued"}) || len(client.records) != 2 {
		t.Fatal(client.records)
	}
	if err := cleanupTXT(ctx, client, journal[1]); !errors.Is(err, ErrDNSRecordMissing) {
		t.Fatal("removed another matching value by name")
	}
	// Crash between provider acceptance and the journal receiving the ID.
	client.records = []DNSRecord{another, original}
	if err := cleanupTXT(ctx, client, journal[0]); err != nil || len(client.records) != 1 || client.records[0] != another {
		t.Fatalf("cleanup=%v records=%v", err, client.records)
	}
}
