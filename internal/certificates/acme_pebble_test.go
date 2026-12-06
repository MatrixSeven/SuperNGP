package certificates

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestACMEHTTPPebble(t *testing.T) {
	pebble := os.Getenv("NGP_TEST_PEBBLE")
	if pebble == "" {
		t.Skip("set NGP_TEST_PEBBLE to run the local ACME integration test")
	}
	dir := t.TempDir()
	certPath, keyPath, trust := testServerCertificate(t, dir)
	t.Setenv("LEGO_CA_CERTIFICATES", certPath)

	const domain = "example.test"
	challenge := &testChallenge{tokens: map[string]string{}}
	l := listenFixture(t)
	httpServer := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.URL.Path, "/.well-known/acme-challenge/")
		challenge.mu.Lock()
		key := challenge.tokens[token]
		challenge.mu.Unlock()
		if !ok || key == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(key))
	})}
	go httpServer.Serve(l)
	t.Cleanup(func() { _ = httpServer.Close() })
	dnsListener := listenFixture(t)
	pc, err := net.ListenPacket("udp", dnsListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	answerDNS := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		response := new(dns.Msg)
		response.SetReply(req)
		for _, question := range req.Question {
			if question.Name == domain+"." && question.Qtype == dns.TypeA {
				response.Answer = append(response.Answer, &dns.A{Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 30}, A: net.IPv4(127, 0, 0, 1)})
			}
		}
		_ = w.WriteMsg(response)
	})
	dnsUDP := &dns.Server{PacketConn: pc, Handler: answerDNS}
	dnsTCP := &dns.Server{Listener: dnsListener, Handler: answerDNS}
	go dnsUDP.ActivateAndServe()
	go dnsTCP.ActivateAndServe()
	t.Cleanup(func() { _ = dnsTCP.Shutdown(); _ = dnsUDP.Shutdown(); _ = pc.Close(); _ = dnsListener.Close() })

	addr, management := fixtureAddress(t), fixtureAddress(t)
	config, err := json.Marshal(map[string]any{"pebble": map[string]any{
		"listenAddress": addr, "managementListenAddress": management, "certificate": certPath, "privateKey": keyPath,
		"httpPort": l.Addr().(*net.TCPAddr).Port, "tlsPort": l.Addr().(*net.TCPAddr).Port,
		"keyAlgorithm": "ecdsa",
	}})
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "pebble.json")
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pebble, "-config", configPath, "-dnsserver", pc.LocalAddr().String())
	cmd.Env = append(os.Environ(), "PEBBLE_VA_NOSLEEP=1", "PEBBLE_WFE_NONCEREJECT=0", "PEBBLE_AUTHZREUSE=0")
	output, err := os.Create(filepath.Join(dir, "pebble.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			data, _ := os.ReadFile(output.Name())
			t.Log(string(data))
		}
	}()
	endpoint := "https://" + addr + "/dir"
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trust}}}
	deadline := time.Now().Add(5 * time.Second)
	for {
		res, err := client.Get(endpoint)
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("Pebble directory unavailable: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	request := Request{Domains: []string{domain}, Email: "admin@example.test", Challenge: "http-01"}
	var serial string
	for i := 0; i < 2; i++ {
		chain, key, err := issueAt(ctx, filepath.Join(dir, "acme"), endpoint, request, challenge)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair([]byte(chain), []byte(key))
		if err != nil {
			t.Fatal(err)
		}
		if len(pair.Certificate) < 2 {
			t.Fatal("missing certificate chain")
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := leaf.VerifyHostname(domain); err != nil {
			t.Fatal(err)
		}
		if leaf.SerialNumber.String() == serial {
			t.Fatal("expected a newly issued certificate")
		}
		serial, request.PreviousChainPEM = leaf.SerialNumber.String(), chain
	}

	challenge.mu.Lock()
	defer challenge.mu.Unlock()
	if len(challenge.tokens) != 0 || challenge.presented != 2 {
		t.Fatalf("unexpected challenge lifecycle: %d present, %d pending", challenge.presented, len(challenge.tokens))
	}
}

type testChallenge struct {
	mu        sync.Mutex
	tokens    map[string]string
	presented int
}

func (p *testChallenge) Present(_, token, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokens[token] = key
	p.presented++
	return nil
}

func (p *testChallenge) CleanUp(_, token, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.tokens, token)
	return nil
}

func listenFixture(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func fixtureAddress(t *testing.T) string {
	l := listenFixture(t)
	defer l.Close()
	return l.Addr().String()
}

func testServerCertificate(t *testing.T, dir string) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	encodedKey, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	encodedCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, encodedCert, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: encodedKey}), 0600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(encodedCert) {
		t.Fatal("cannot load fixture CA")
	}
	return certPath, keyPath, pool
}
