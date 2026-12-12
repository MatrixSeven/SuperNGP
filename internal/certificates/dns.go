package certificates

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge/dns01"
	"golang.org/x/net/idna"
)

type DNSRecord struct {
	ID    string `json:"id,omitempty"`
	Zone  string `json:"zone"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
	Line  string `json:"line,omitempty"`
}

type dnsAPI interface {
	list(context.Context, string) ([]DNSRecord, error)
	apply(context.Context, DNSRecord) (DNSRecord, error)
	remove(context.Context, DNSRecord) error
}

var underscoreLabel = regexp.MustCompile(`^_[a-z0-9_-]{1,62}$`)

func validateProvider(provider string, creds map[string]string) error {
	switch provider {
	case "alidns":
		if creds["accessKeyId"] == "" || creds["accessKeySecret"] == "" {
			return errors.New("AliDNS requires an AccessKey ID and secret")
		}
	case "tencentcloud":
		if creds["secretId"] == "" || creds["secretKey"] == "" {
			return errors.New("DNSPod requires a SecretId and SecretKey")
		}
	default:
		return fmt.Errorf("unsupported DNS provider %q", provider)
	}
	return nil
}

func dnsClient(provider string, creds map[string]string) (dnsAPI, error) {
	if err := validateProvider(provider, creds); err != nil {
		return nil, err
	}
	if provider == "alidns" {
		return newAliDNS(creds)
	}
	return newTencentDNS(creds)
}

func ListDNS(ctx context.Context, provider string, credentials map[string]string, zone string) ([]DNSRecord, error) {
	zone, err := normalizeHost(zone, false)
	if err != nil {
		return nil, err
	}
	client, err := dnsClient(provider, credentials)
	if err != nil {
		return nil, err
	}
	return client.list(ctx, zone)
}

func ApplyDNS(ctx context.Context, provider string, credentials map[string]string, record DNSRecord) (DNSRecord, error) {
	record, err := validateRecord(record)
	if err != nil {
		return DNSRecord{}, err
	}
	client, err := dnsClient(provider, credentials)
	if err != nil {
		return DNSRecord{}, err
	}
	if record.ID != "" {
		old, err := recordInZone(ctx, client, record.Zone, record.ID)
		if err != nil {
			return DNSRecord{}, err
		}
		if record.Line == "" {
			record.Line = old.Line
		}
	}
	return client.apply(ctx, record)
}

func DeleteDNS(ctx context.Context, provider string, credentials map[string]string, record DNSRecord) error {
	zone, err := normalizeHost(record.Zone, false)
	if err != nil {
		return err
	}
	if record.ID == "" {
		return errors.New("a DNS record ID is required")
	}
	client, err := dnsClient(provider, credentials)
	if err != nil {
		return err
	}
	existing, err := recordInZone(ctx, client, zone, record.ID)
	if err != nil {
		return err
	}
	return client.remove(ctx, existing)
}

func recordInZone(ctx context.Context, client dnsAPI, zone, id string) (DNSRecord, error) {
	records, err := client.list(ctx, zone)
	if err != nil {
		return DNSRecord{}, err
	}
	for _, record := range records {
		if record.ID == id {
			return record, nil
		}
	}
	return DNSRecord{}, errors.New("DNS record no longer exists in this zone")
}

func validateRecord(record DNSRecord) (DNSRecord, error) {
	zone, err := normalizeHost(record.Zone, false)
	if err != nil {
		return DNSRecord{}, err
	}
	record.Zone = zone
	record.Name = strings.ToLower(strings.TrimSpace(record.Name))
	if record.Name == "" || strings.EqualFold(strings.TrimSuffix(record.Name, "."), zone) {
		record.Name = "@"
	}
	record.Name = strings.TrimSuffix(strings.TrimSuffix(record.Name, "."), "."+zone)
	if record.Name != "@" {
		parts := strings.Split(record.Name, ".")
		for i, part := range parts {
			if part == "*" && i == 0 || underscoreLabel.MatchString(part) {
				continue
			}
			ascii, err := idna.Lookup.ToASCII(part)
			if err != nil || ascii == "" || len(ascii) > 63 || strings.Contains(ascii, ".") {
				return DNSRecord{}, errors.New("invalid DNS record name")
			}
			parts[i] = ascii
		}
		record.Name = strings.Join(parts, ".")
	}
	record.Type = strings.ToUpper(strings.TrimSpace(record.Type))
	record.Value = strings.TrimSpace(record.Value)
	if record.TTL == 0 {
		record.TTL = 600
	}
	if record.TTL < 1 || record.TTL > 86400 {
		return DNSRecord{}, errors.New("DNS TTL must be between 1 and 86400 seconds")
	}
	switch record.Type {
	case "A", "AAAA":
		ip, err := netip.ParseAddr(record.Value)
		if err != nil || ip.Zone() != "" || ip.Is4() != (record.Type == "A") || ip.Is4In6() {
			return DNSRecord{}, fmt.Errorf("invalid %s address", record.Type)
		}
		record.Value = ip.String()
	case "CNAME":
		record.Value, err = normalizeHost(record.Value, false)
		if err != nil {
			return DNSRecord{}, err
		}
	case "TXT":
		if record.Value == "" || strings.ContainsAny(record.Value, "\r\n\x00") {
			return DNSRecord{}, errors.New("invalid TXT value")
		}
	default:
		return DNSRecord{}, errors.New("supported DNS records are A, AAAA, CNAME, and TXT")
	}
	return record, nil
}

type dnsChallenge struct {
	ctx      context.Context
	provider string
	creds    map[string]string
	mu       sync.Mutex
	journal  DNSJournal
	records  map[string]DNSCleanup
}

func (d *dnsChallenge) Present(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(strings.TrimPrefix(domain, "*."), keyAuth)
	zone, err := dns01.FindZoneByFqdn(info.EffectiveFQDN)
	if err != nil {
		return err
	}
	zone = dns01.UnFqdn(zone)
	name := dns01.UnFqdn(info.EffectiveFQDN)
	if name == zone {
		name = "@"
	} else if strings.HasSuffix(name, "."+zone) {
		name = strings.TrimSuffix(name, "."+zone)
	} else {
		return errors.New("challenge name does not belong to the authoritative zone")
	}
	record, err := validateRecord(DNSRecord{Zone: zone, Name: name, Type: "TXT", Value: info.Value, TTL: 600})
	if err != nil {
		return err
	}
	client, err := dnsClient(d.provider, d.creds)
	if err != nil {
		return err
	}
	return d.presentTXT(client, token, record)
}

func (d *dnsChallenge) CleanUp(_, token, _ string) error {
	d.mu.Lock()
	record, exists := d.records[token]
	d.mu.Unlock()
	if !exists {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.ctx), 30*time.Second)
	defer cancel()
	if err := CleanupDNS(ctx, d.provider, d.creds, record); err != nil {
		return err
	}
	if d.journal != nil {
		return d.journal(record, true)
	}
	return nil
}

func (d *dnsChallenge) Timeout() (time.Duration, time.Duration) {
	return 5 * time.Minute, 5 * time.Second
}
