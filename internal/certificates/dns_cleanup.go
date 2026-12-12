package certificates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// DNSCleanup contains only the evidence needed to match a temporary TXT.
// Neither the challenge value nor provider credentials belong in this journal.
type DNSCleanup struct {
	Zone      string `json:"zone"`
	Name      string `json:"name"`
	RecordID  string `json:"recordId,omitempty"`
	ValueHash string `json:"valueHash"`
}

type DNSJournal func(proof DNSCleanup, done bool) error

var (
	ErrDNSRecordChanged = errors.New("DNS challenge record was changed or is ambiguous")
	ErrDNSRecordMissing = errors.New("DNS challenge record not found")
)

func dnsProof(record DNSRecord) DNSCleanup {
	sum := sha256.Sum256([]byte(record.Value))
	return DNSCleanup{Zone: record.Zone, Name: record.Name, RecordID: record.ID, ValueHash: hex.EncodeToString(sum[:])}
}

func (proof DNSCleanup) matches(record DNSRecord) bool {
	return strings.EqualFold(record.Zone, proof.Zone) && strings.EqualFold(record.Name, proof.Name) &&
		strings.EqualFold(record.Type, "TXT") && proof.ValueHash == dnsProof(record).ValueHash
}

func (d *dnsChallenge) presentTXT(client dnsAPI, token string, record DNSRecord) error {
	proof := dnsProof(record)
	if d.journal != nil {
		// Save the intent before making a remote change. This also covers a
		// timeout/crash between successful creation and receipt of the record ID.
		existing, err := client.list(d.ctx, proof.Zone)
		if err != nil {
			return err
		}
		for _, old := range existing {
			if proof.matches(old) {
				return ErrDNSRecordChanged
			}
		}
		if err := d.journal(proof, false); err != nil {
			return err
		}
	}
	created, err := client.apply(d.ctx, record)
	if err != nil {
		return err
	}
	if created.ID == "" {
		return errors.New("DNS provider returned no record ID")
	}
	proof.RecordID = created.ID
	d.mu.Lock()
	d.records[token] = proof
	d.mu.Unlock()
	if d.journal != nil {
		return d.journal(proof, false)
	}
	return nil
}

func CleanupDNS(ctx context.Context, provider string, creds map[string]string, proof DNSCleanup) error {
	client, err := dnsClient(provider, creds)
	if err != nil {
		return err
	}
	return cleanupTXT(ctx, client, proof)
}

func cleanupTXT(ctx context.Context, client dnsAPI, proof DNSCleanup) error {
	records, err := client.list(ctx, proof.Zone)
	if err != nil {
		return err
	}
	var owned DNSRecord
	for _, record := range records {
		if proof.RecordID != "" && record.ID != proof.RecordID {
			continue
		}
		if !proof.matches(record) {
			if proof.RecordID != "" {
				return ErrDNSRecordChanged
			}
			continue
		}
		// Without an acknowledged ID, accept only the single exact challenge
		// digest that was absent in the preflight. Never remove by name alone.
		if owned.ID != "" || record.ID == "" {
			return ErrDNSRecordChanged
		}
		owned = record
	}
	if owned.ID == "" {
		return ErrDNSRecordMissing
	}
	return client.remove(ctx, owned)
}
