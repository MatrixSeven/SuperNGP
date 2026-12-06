package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/challenge"
	"super-ngp/internal/certificates"
	"super-ngp/internal/protocol"
)

func awaitCertificate[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for certificate job")
		var zero T
		return zero
	}
}
func awaitJournal(t *testing.T, path, state string) certificateJournal {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	var journal certificateJournal
	for time.Now().Before(end) {
		journal = certificateJournal{}
		if readJSON(path, &journal) == nil && journal.State == state {
			return journal
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("missing certificate journal state %s", state)
	return journal
}
func testJob(id string) protocol.CertificateJob {
	return protocol.CertificateJob{ID: id, CertificateID: "cert", Domains: []string{"worker.test"}, Email: "admin@worker.test", Staging: true, PreviousChainPEM: "previous-public-chain", Deadline: time.Now().Add(4 * time.Minute)}
}
func TestCertificateResultReplayAfterLostAcknowledgementAndRestart(t *testing.T) {
	dir := t.TempDir()
	pair := testCert(t, "worker.test")
	job := testJob("job-first")
	var issued, uploads atomic.Int32
	upload := make(chan protocol.CertificateResult, 4)
	present := make(chan struct{})
	release := make(chan struct{})
	cleanup := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer enrolled" || r.Method != "POST" {
			http.Error(w, "auth", 401)
			return
		}
		switch r.URL.Path {
		case protocol.CertificatePath + job.ID + "/challenge":
			var in protocol.CertificateChallenge
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.NodeID != "worker" || in.Domain != "worker.test" || in.Token != "token" || in.KeyAuthorization != "token.thumb" {
				http.Error(w, "invalid", 400)
				return
			}
			switch in.Action {
			case "present":
				close(present)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			case "cleanup":
				close(cleanup)
			default:
				http.Error(w, "invalid", 400)
				return
			}
		case protocol.CertificatePath + job.ID + "/result":
			var in protocol.CertificateResult
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid", 400)
				return
			}
			upload <- in
			if uploads.Add(1) == 1 { // Master persisted the first POST. Simulate a lost reply.
				<-r.Context().Done()
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer server.Close()
	issuer := func(ctx context.Context, accounts string, req certificates.Request, provider challenge.Provider) (string, string, error) {
		issued.Add(1)
		if accounts != filepath.Join(dir, "acme", "accounts") || req.Challenge != "http-01" || !req.Staging || req.PreviousChainPEM != job.PreviousChainPEM || req.Email != job.Email || len(req.Domains) != 1 || req.Domains[0] != "worker.test" {
			t.Error("local account or renewal metadata not propagated")
		}
		if err := provider.Present("worker.test", "token", "token.thumb"); err != nil {
			return "", "", err
		}
		if err := provider.CleanUp("worker.test", "token", "token.thumb"); err != nil {
			return "", "", err
		}
		return pair.ChainPEM, pair.KeyPEM, nil
	}
	remote := newAPI(identity{Master: server.URL, NodeID: "worker", Token: "enrolled"})
	first := startCertificateJobs(context.Background(), dir, remote, issuer)
	defer first.close()
	first.offer(job)
	awaitCertificate(t, present)
	if first.activeID() != job.ID {
		t.Fatal("issuer did not report in-flight job while waiting for ingress")
	}
	first.offer(job)
	close(release)
	awaitCertificate(t, cleanup)
	saved := awaitCertificate(t, upload)
	if saved.NodeID != "worker" || saved.ChainPEM != pair.ChainPEM || saved.KeyPEM != pair.KeyPEM || saved.Error != "" {
		t.Fatal("wrong certificate result")
	}
	path := first.journalPath(job.ID)
	journal := awaitJournal(t, path, "ready")
	if journal.Result == nil || journal.Result.KeyPEM != pair.KeyPEM {
		t.Fatal("successful result was not saved before upload")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0600 {
			t.Fatal("certificate journal permissions", err)
		}
	}
	first.close()
	second := startCertificateJobs(context.Background(), dir, remote, issuer)
	defer second.close()
	replay := awaitCertificate(t, upload)
	if replay != saved {
		t.Fatal("Worker changed result on replay")
	}
	journal = awaitJournal(t, path, "finished")
	if journal.Result != nil {
		t.Fatal("acknowledged private key retained in journal")
	}
	second.offer(job)
	time.Sleep(40 * time.Millisecond)
	if issued.Load() != 1 || uploads.Load() != 2 {
		t.Fatalf("orders=%d uploads=%d", issued.Load(), uploads.Load())
	}
}
func TestInterruptedCertificateOrderIsNeverSilentlyReissued(t *testing.T) {
	dir := t.TempDir()
	job := testJob("interrupted")
	path := filepath.Join(dir, "acme", "jobs", job.ID+".json")
	if err := writeJSON(path, certificateJournal{NodeID: "worker", State: "issuing", Deadline: job.Deadline}); err != nil {
		t.Fatal(err)
	}
	uploaded := make(chan protocol.CertificateResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data protocol.CertificateResult
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			http.Error(w, "body", 400)
			return
		}
		uploaded <- data
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer server.Close()
	remote := newAPI(identity{Master: server.URL, NodeID: "worker", Token: "enrolled"})
	runner := startCertificateJobs(context.Background(), dir, remote, func(context.Context, string, certificates.Request, challenge.Provider) (string, string, error) {
		t.Error("duplicate CA order")
		return "", "", nil
	})
	defer runner.close()
	result := awaitCertificate(t, uploaded)
	if result.Error == "" || result.KeyPEM != "" || result.ChainPEM != "" {
		t.Fatal("missing interrupted-order report")
	}
	awaitJournal(t, path, "finished")
}

func TestRejectedCertificateCompletesWithErrorWithoutIssuingAgain(t *testing.T) {
	dir := t.TempDir()
	job := testJob("rejected")
	pair := testCert(t, "worker.test")
	got := make(chan protocol.CertificateResult, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result protocol.CertificateResult
		if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
			http.Error(w, "body", 400)
			return
		}
		got <- result
		if result.KeyPEM != "" {
			http.Error(w, "Master rejected SAN", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer server.Close()
	remote := newAPI(identity{Master: server.URL, NodeID: "worker"})
	var orders atomic.Int32
	jobs := startCertificateJobs(context.Background(), dir, remote, func(context.Context, string, certificates.Request, challenge.Provider) (string, string, error) {
		orders.Add(1)
		return pair.ChainPEM, pair.KeyPEM, nil
	})
	defer jobs.close()
	jobs.offer(job)
	if first := awaitCertificate(t, got); first.KeyPEM == "" || first.Error != "" {
		t.Fatal("missing initial certificate upload")
	}
	if second := awaitCertificate(t, got); second.Error == "" || second.KeyPEM != "" || second.ChainPEM != "" {
		t.Fatal("missing clean failure report")
	}
	journal := awaitJournal(t, jobs.journalPath(job.ID), "finished")
	if journal.Result != nil || orders.Load() != 1 {
		t.Fatal("retained or repeated refused order")
	}
}
