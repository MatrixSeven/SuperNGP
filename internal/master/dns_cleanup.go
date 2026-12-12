package master

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"super-ngp/internal/certificates"
)

const dnsCleanupKind = "dns-01-cleanup"

type pendingDNSCleanup struct {
	certificates.DNSCleanup
	CertificateID string    `json:"certificateId"`
	DomainID      string    `json:"domainId,omitempty"`
	Provider      string    `json:"provider"`
	Created       time.Time `json:"created"`
}

func (j pendingDNSCleanup) key() string {
	return hash(j.CertificateID + "/" + j.Zone + "/" + j.Name + "/" + j.ValueHash)
}

func (s *Server) dnsJournal(cert certRecord, provider string) certificates.DNSJournal {
	return func(proof certificates.DNSCleanup, done bool) error {
		task := pendingDNSCleanup{DNSCleanup: proof, CertificateID: cert.ID, DomainID: cert.DomainID, Provider: provider, Created: time.Now().UTC()}
		if done {
			return remove(s.db, dnsCleanupKind, task.key())
		}
		return put(s.db, dnsCleanupKind, task.key(), task)
	}
}

func (s *Server) startDNSCleanup() {
	s.wg.Go(func() {
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
				if err := s.retryDNSCleanup(certificates.CleanupDNS); err != nil && s.ctx.Err() == nil {
					log.Printf("master: DNS cleanup journal: %v", err)
				}
				timer.Reset(time.Minute)
			}
		}
	})
}

func (s *Server) retryDNSCleanup(clean func(context.Context, string, map[string]string, certificates.DNSCleanup) error) error {
	tasks, err := list[pendingDNSCleanup](s.db, dnsCleanupKind)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		// The active ACME task owns its TXT until completion. Read the journal
		// again after checking the issuer, as it may just have finished cleanup.
		s.issueMu.Lock()
		active := s.issuing[task.CertificateID]
		s.issueMu.Unlock()
		if active {
			continue
		}
		current, err := load[pendingDNSCleanup](s.db, dnsCleanupKind, task.key())
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if current != task {
			continue
		}
		var provider string
		var credentials map[string]string
		if task.DomainID != "" {
			domain, err := load[domainAccount](s.db, "domain", task.DomainID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			provider, credentials = domain.Provider, domain.Credentials
		} else {
			cert, err := load[certRecord](s.db, "certificate", task.CertificateID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			provider, credentials = cert.DNSProvider, cert.Credentials
		}
		label := task.Name + " · " + task.Zone
		if task.Provider != provider || !credentialsOK(provider, credentials) {
			s.notice("dns-cleanup:"+task.key(), "dns_cleanup_failed", "验证记录待清理", label+" 的原 DNS 凭据不可用，请复核")
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		err = clean(ctx, provider, credentials, task.DNSCleanup)
		cancel()
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		switch {
		case err == nil:
		case errors.Is(err, certificates.ErrDNSRecordMissing):
			// A create may still be propagating. An already-deleted record is
			// considered complete only after allowing for that delay.
			if time.Since(task.Created) < 5*time.Minute {
				continue
			}
		case errors.Is(err, certificates.ErrDNSRecordChanged):
			s.notice("dns-cleanup:"+task.key(), "dns_cleanup_changed", "验证记录已变化", label+" 与原记录不符，已停止自动删除，请人工核对")
		default:
			// Do not include cloud SDK errors, which can contain credential material.
			s.notice("dns-cleanup:"+task.key(), "dns_cleanup_failed", "验证记录清理失败", label+" 将自动重试")
			continue
		}
		if err := remove(s.db, dnsCleanupKind, task.key()); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}
