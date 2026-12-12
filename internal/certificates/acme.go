package certificates

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"super-ngp/internal/protocol"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"
	"golang.org/x/net/idna"
)

type Request struct {
	DNSJournal       DNSJournal
	Domains          []string
	Email            string
	Challenge        string
	DNSProvider      string
	Credentials      map[string]string
	Staging          bool
	PreviousChainPEM string
}

type account struct {
	email      string
	key        *ecdsa.PrivateKey
	registered *registration.Resource
}

func (a *account) GetEmail() string                        { return a.email }
func (a *account) GetPrivateKey() crypto.PrivateKey        { return a.key }
func (a *account) GetRegistration() *registration.Resource { return a.registered }

var registerMu sync.Mutex

func Issue(ctx context.Context, stateDir string, req Request, httpProvider challenge.Provider) (chainPEM, keyPEM string, err error) {
	endpoint := lego.LEDirectoryProduction
	if req.Staging {
		endpoint = lego.LEDirectoryStaging
	}
	return issueAt(ctx, stateDir, endpoint, req, httpProvider)
}

// IssueHTTP keeps the ACME account on the assigned Worker and produces the PEM
// pair that will go through Master before being deployed to the target nodes.
func IssueHTTP(ctx context.Context, stateDir string, req Request, provider challenge.Provider) (string, string, error) {
	if provider == nil {
		return "", "", errors.New("HTTP-01 needs a deployed challenge endpoint")
	}
	endpoint := lego.LEDirectoryProduction
	if req.Staging {
		endpoint = lego.LEDirectoryStaging
		// Local operators can run staged end-to-end checks with Pebble. The
		// Master wire format never sets the CA address.
		if fixture := os.Getenv("NGP_ACME_STAGING_DIRECTORY"); fixture != "" {
			u, err := url.Parse(fixture)
			if err != nil || u.Scheme != "https" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Fragment != "" || u.Path == "" {
				return "", "", errors.New("ACME staging override requires a loopback HTTPS directory")
			}
			endpoint = u.String()
		}
	}
	req.Challenge = "http-01"
	return issueWithProvider(ctx, stateDir, endpoint, req, provider, true)
}

func issueAt(ctx context.Context, stateDir, endpoint string, req Request, httpProvider challenge.Provider) (chainPEM, keyPEM string, err error) {
	var provider challenge.Provider
	switch req.Challenge {
	case "http-01":
		provider = httpProvider
		if provider == nil {
			return "", "", errors.New("HTTP-01 needs a deployed challenge endpoint")
		}
	case "dns-01":
		if err := validateProvider(req.DNSProvider, req.Credentials); err != nil {
			return "", "", err
		}
		provider = &dnsChallenge{ctx: ctx, provider: req.DNSProvider, creds: req.Credentials, journal: req.DNSJournal, records: map[string]DNSCleanup{}}
	default:
		return "", "", errors.New("choose HTTP-01 or DNS-01")
	}
	return issueWithProvider(ctx, stateDir, endpoint, req, provider, false)
}

func issueWithProvider(ctx context.Context, stateDir, endpoint string, req Request, provider challenge.Provider, localIssuer bool) (chainPEM, keyPEM string, err error) {
	email, err := mail.ParseAddress(strings.TrimSpace(req.Email))
	if err != nil || email.Name != "" {
		return "", "", errors.New("Let's Encrypt requires a valid account email")
	}
	domains := make([]string, 0, len(req.Domains))
	seen := make(map[string]bool)
	for _, domain := range req.Domains {
		if ip := protocol.HostIP(strings.TrimSpace(domain)); ip.IsValid() {
			domain = ip.String()
		} else {
			domain, err = normalizeHost(domain, true)
			if err != nil {
				return "", "", err
			}
		}
		if strings.HasPrefix(domain, "*.") && req.Challenge != "dns-01" {
			return "", "", errors.New("wildcard certificates require DNS-01")
		}
		if !seen[domain] {
			domains = append(domains, domain)
			seen[domain] = true
		}
	}
	if len(domains) == 0 || len(domains) > 100 {
		return "", "", errors.New("provide one to 100 certificate domains")
	}
	obtain := certificate.ObtainRequest{Domains: domains, Bundle: true}
	ipCertificate := protocol.HasIPHost(domains)
	if ipCertificate {
		if req.Challenge != "http-01" {
			return "", "", errors.New("IP certificates require HTTP-01")
		}
		obtain.Profile = "shortlived"
	}
	client, err := accountClient(ctx, stateDir, email.Address, endpoint, ipCertificate)
	if err != nil {
		return "", "", err
	}
	if req.Challenge == "http-01" {
		err = client.Challenge.SetHTTP01Provider(provider)
	} else {
		err = client.Challenge.SetDNS01Provider(provider)
	}
	if err != nil {
		return "", "", err
	}
	var marker string
	if localIssuer {
		// ARI replacement is valid only under the account that obtained the old
		// cert. A newly assigned Worker can issue without a replacement claim.
		sorted := slices.Clone(domains)
		slices.Sort(sorted)
		dir := accountDir(stateDir, email.Address, endpoint)
		key, _ := os.ReadFile(filepath.Join(dir, "key.der"))
		keyID := sha256.Sum256(key)
		domainKey := sha256.Sum256([]byte(fmt.Sprintf("%x\n%s", keyID, strings.Join(sorted, "\n"))))
		marker = filepath.Join(dir, fmt.Sprintf("owned-%x", domainKey[:16]))
		owned, _ := os.ReadFile(marker)
		if string(owned) != fingerprintPEM([]byte(req.PreviousChainPEM)) {
			req.PreviousChainPEM = ""
		}
	}
	if block, _ := pem.Decode([]byte(req.PreviousChainPEM)); block != nil {
		if previous, err := x509.ParseCertificate(block.Bytes); err == nil {
			obtain.ReplacesCertID, _ = certificate.MakeARICertID(previous)
		}
	}
	result, err := client.Certificate.Obtain(obtain)
	if err != nil {
		return "", "", err
	}
	if marker != "" {
		// A missing or stale marker only omits the optional ARI replacement on the
		// next issuance. Returning a successful order takes priority.
		_ = writePrivateFile(marker, []byte(fingerprintPEM(result.Certificate)))
	}
	return string(result.Certificate), string(result.PrivateKey), nil
}

func fingerprintPEM(chain []byte) string {
	block, _ := pem.Decode(chain)
	if block == nil {
		return ""
	}
	digest := sha256.Sum256(block.Bytes)
	return hex.EncodeToString(digest[:])
}

func accountDir(dir, email, endpoint string) string {
	id := sha256.Sum256([]byte(endpoint + "\n" + email))
	return filepath.Join(dir, hex.EncodeToString(id[:16]))
}

func accountClient(ctx context.Context, dir, email, endpoint string, ipCertificate bool) (*lego.Client, error) {
	registerMu.Lock()
	defer registerMu.Unlock()
	accountDir := accountDir(dir, email, endpoint)
	if err := os.MkdirAll(accountDir, 0700); err != nil {
		return nil, err
	}
	a := &account{email: email}
	keyPath := filepath.Join(accountDir, "key.der")
	keyData, err := os.ReadFile(keyPath)
	switch {
	case err == nil:
		a.key, err = x509.ParseECPrivateKey(keyData)
	case errors.Is(err, os.ErrNotExist):
		a.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err == nil {
			keyData, err = x509.MarshalECPrivateKey(a.key)
		}
		if err == nil {
			err = writePrivateFile(keyPath, keyData)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("load Let's Encrypt account key: %w", err)
	}
	regPath := filepath.Join(accountDir, "registration.json")
	if data, err := os.ReadFile(regPath); err == nil {
		if err := json.Unmarshal(data, &a.registered); err != nil || a.registered == nil || a.registered.URI == "" {
			return nil, errors.New("invalid Let's Encrypt registration file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	config := lego.NewConfig(a)
	config.CADirURL = endpoint
	config.Certificate.KeyType = certcrypto.EC256
	// Let's Encrypt accepts IP identifiers in subjectAltName, not in Common Name.
	config.Certificate.DisableCommonName = ipCertificate
	config.Certificate.Timeout = 2 * time.Minute
	config.HTTPClient.Transport = accountTransport{ctx: ctx, inner: config.HTTPClient.Transport}
	client, err := lego.NewClient(config)
	if err != nil {
		return nil, err
	}
	if a.registered == nil {
		a.registered, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(a.registered)
		if err != nil {
			return nil, err
		}
		if err := writePrivateFile(regPath, data); err != nil {
			return nil, err
		}
	}
	return client, nil
}

type accountTransport struct {
	ctx   context.Context
	inner http.RoundTripper
}

type responseBody struct {
	io.ReadCloser
	release func()
}

func (b *responseBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

func (t accountTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	// Preserve the HTTP client's own deadline and cancel active requests when the job stops.
	ctx, cancel := context.WithCancel(request.Context())
	stop := context.AfterFunc(t.ctx, cancel)
	response, err := t.inner.RoundTrip(request.Clone(ctx))
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	response.Body = &responseBody{ReadCloser: response.Body, release: func() { stop(); cancel() }}
	return response, nil
}

func writePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-account-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func normalizeHost(value string, allowWildcard bool) (string, error) {
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	wildcard := allowWildcard && strings.HasPrefix(value, "*.")
	if wildcard {
		value = strings.TrimPrefix(value, "*.")
	}
	name, err := idna.Lookup.ToASCII(value)
	if err != nil || len(name) > 253 || !strings.Contains(name, ".") || strings.ContainsAny(name, "_*/:@ ") {
		return "", fmt.Errorf("invalid DNS name %q", value)
	}
	if wildcard {
		return "*." + name, nil
	}
	return name, nil
}
