package worker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge"

	"super-ngp/internal/certificates"
	"super-ngp/internal/protocol"
)

type httpIssuer func(context.Context, string, certificates.Request, challenge.Provider) (string, string, error)

// The account key stays in accounts/. Each independent journal only holds a
// certificate private key between successful issuance and Master acknowledgement.
type certificateJournal struct {
	NodeID   string                      `json:"nodeId"`
	Deadline time.Time                   `json:"deadline"`
	State    string                      `json:"state"` // issuing, ready, finished
	Result   *protocol.CertificateResult `json:"result,omitempty"`
}

type certificateJobs struct {
	base   string
	api    *api
	issue  httpIssuer
	jobs   chan protocol.CertificateJob
	done   chan struct{}
	cancel context.CancelFunc
	mu     sync.Mutex
	active string
	// Worker events are emitted exclusively by the agent's main loop, which owns Runtime.
	events chan string
}

func startCertificateJobs(parent context.Context, dir string, client *api, issue httpIssuer) *certificateJobs {
	ctx, cancel := context.WithCancel(parent)
	j := &certificateJobs{base: filepath.Join(dir, "acme"), api: client, issue: issue, jobs: make(chan protocol.CertificateJob, 1), done: make(chan struct{}), cancel: cancel, events: make(chan string, 8)}
	go j.run(ctx)
	return j
}
func (j *certificateJobs) close()              { j.cancel(); <-j.done }
func (j *certificateJobs) activeID() string    { j.mu.Lock(); defer j.mu.Unlock(); return j.active }
func (j *certificateJobs) setActive(id string) { j.mu.Lock(); j.active = id; j.mu.Unlock() }
func (j *certificateJobs) offer(job protocol.CertificateJob) {
	if !identifier.MatchString(job.ID) || job.ID == j.activeID() {
		return
	}
	select {
	case j.jobs <- job:
	default:
	}
}
func (j *certificateJobs) event(id, msg string) {
	select {
	case j.events <- "certificate job " + id + ": " + msg:
	default:
	}
}
func (j *certificateJobs) journalPath(id string) string {
	return filepath.Join(j.base, "jobs", id+".json")
}
func (j *certificateJobs) run(ctx context.Context) {
	defer close(j.done)
	files, err := os.ReadDir(filepath.Join(j.base, "jobs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		j.event("recovery", "cannot read private job directory")
	}
	for _, file := range files {
		if ctx.Err() != nil {
			return
		}
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if ok && identifier.MatchString(id) && file.Type().IsRegular() {
			j.process(ctx, id, nil)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-j.jobs:
			j.process(ctx, job.ID, &job)
		}
	}
}
func (j *certificateJobs) process(parent context.Context, id string, job *protocol.CertificateJob) {
	j.setActive(id)
	defer j.setActive("")
	path := j.journalPath(id)
	var rec certificateJournal
	err := readJSON(path, &rec)
	fresh := errors.Is(err, os.ErrNotExist)
	switch {
	case fresh:
		if job == nil || !time.Now().Before(job.Deadline) {
			return
		}
		rec = certificateJournal{NodeID: j.api.id.NodeID, Deadline: job.Deadline, State: "issuing"}
	case err != nil || rec.NodeID != j.api.id.NodeID:
		j.event(id, "cannot verify the local job journal")
		return
	case !time.Now().Before(rec.Deadline):
		// The Master expires this job and removes any challenge. Never send its
		// key under another assignment or issue an order after the deadline.
		if err := os.Remove(path); err != nil {
			j.event(id, "cannot remove expired journal")
		}
		return
	case rec.State == "finished":
		return
	}
	ctx, cancel := context.WithDeadline(parent, rec.Deadline)
	defer cancel()
	result := protocol.CertificateResult{NodeID: j.api.id.NodeID}
	switch {
	case fresh:
		// A restart anywhere after this commit must not place a second CA order.
		if err := writeJSON(path, rec); err != nil {
			result.Error = "Worker cannot persist the certificate job before issuance"
			_ = j.send(ctx, id, "result", result)
			j.event(id, "cannot create private job journal")
			return
		}
		request := certificates.Request{Email: job.Email, Domains: job.Domains, Challenge: "http-01", Staging: job.Staging, PreviousChainPEM: job.PreviousChainPEM}
		provider := &workerChallenge{ctx: ctx, jobs: j, id: id}
		chain, key, err := j.issue(ctx, filepath.Join(j.base, "accounts"), request, provider)
		if err == nil {
			if _, e := tls.X509KeyPair([]byte(chain), []byte(key)); e != nil {
				err = errors.New("CA returned a mismatched certificate and private key")
			}
		}
		if err != nil {
			result.Error = issuanceError(err)
		} else {
			result.ChainPEM = chain
			result.KeyPEM = key
		}
	case rec.State == "issuing":
		result.Error = "Worker restarted during an ACME order before its result was saved; start a new issuance job"
	case rec.State == "ready" && rec.Result != nil:
		result = *rec.Result
	default:
		j.event(id, "unexpected certificate journal state")
		return
	}
	for {
		if rec.State != "ready" {
			rec.State = "ready"
			rec.Result = &result
			for {
				if err := writeJSON(path, rec); err == nil {
					break
				}
				if !pause(ctx, time.Second) {
					j.event(id, "cannot persist certificate result")
					return
				}
			}
		}
		err = j.send(ctx, id, "result", result)
		// Acknowledgement may have been lost. Keep the exact submitted result
		// on shutdown and replay it next time the same Worker starts.
		if err != nil && parent.Err() != nil {
			return
		}
		var denied *statusError
		if result.Error == "" && errors.As(err, &denied) && denied.code == http.StatusBadRequest {
			// Master validated and refused these bytes. Finish the still-active
			// job with an error instead of leaving the operator waiting to expire.
			result = protocol.CertificateResult{NodeID: j.api.id.NodeID, Error: "Master rejected the issued certificate or key during validation"}
			rec.State = ""
			continue
		}
		break
	}
	if err != nil {
		j.event(id, "result rejected or delivery deadline reached")
	}
	// Persist a tombstone without PEM data. A duplicate sync response already in
	// flight cannot submit another order, even when it arrives after the receipt.
	rec.State = "finished"
	rec.Result = nil
	if err := writeJSON(path, rec); err != nil {
		j.event(id, "cannot clear acknowledged certificate result")
	}
}

func issuanceError(err error) string {
	msg := err.Error()
	if strings.Contains(strings.ToUpper(msg), "PRIVATE KEY") || strings.Contains(msg, "-----BEGIN") {
		return "ACME issuance failed"
	}
	if len(msg) > 1600 {
		msg = msg[:1600]
	}
	return msg
}

type workerChallenge struct {
	ctx  context.Context
	jobs *certificateJobs
	id   string
}

func (c *workerChallenge) Present(domain, token, key string) error {
	return c.update("present", domain, token, key)
}
func (c *workerChallenge) CleanUp(domain, token, key string) error {
	return c.update("cleanup", domain, token, key)
}
func (c *workerChallenge) update(action, domain, token, key string) error {
	return c.jobs.send(c.ctx, c.id, "challenge", protocol.CertificateChallenge{NodeID: c.jobs.api.id.NodeID, Action: action, Domain: domain, Token: token, KeyAuthorization: key})
}
func (j *certificateJobs) send(ctx context.Context, id, operation string, payload any) error {
	// Present waits until every ingress has applied its challenge revision. This
	// client is independent of, and may outlive, a normal 35s sync request.
	client := *j.api.client
	client.Timeout = 150 * time.Second
	if operation == "result" {
		client.Timeout = 30 * time.Second
	}
	remote := api{id: j.api.id, client: &client}
	delay := time.Second
	for ctx.Err() == nil {
		var receipt struct {
			OK bool `json:"ok"`
		}
		err := remote.post(ctx, protocol.CertificatePath+id+"/"+operation, payload, &receipt)
		if err == nil && receipt.OK {
			return nil
		}
		var rejected *statusError
		if errors.As(err, &rejected) && rejected.code < 500 && rejected.code != http.StatusTooManyRequests && rejected.code != http.StatusRequestTimeout {
			return err
		}
		if !pause(ctx, delay) {
			break
		}
		delay = min(8*time.Second, delay*2)
	}
	return fmt.Errorf("certificate %s: %w", operation, ctx.Err())
}
