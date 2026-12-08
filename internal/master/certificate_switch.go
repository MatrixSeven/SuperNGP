package master

import (
	"database/sql"
	"net/http"
	"slices"

	"super-ngp/internal/protocol"
)

type certificateBinding struct {
	ServiceID             string  `json:"serviceId"`
	CertificateID         string  `json:"certificateId"`
	ExpectedCertificateID *string `json:"expectedCertificateId,omitempty"`
}

type certificateSwitchResult struct {
	Updated   int              `json:"updated"`
	Revisions map[string]int64 `json:"revisions"`
}

func (s *Server) serviceCertificateOptions(_ http.ResponseWriter, r *http.Request) (any, error) {
	result := struct {
		CurrentCertificateID string       `json:"currentCertificateId"`
		Certificates         []certRecord `json:"certificates"`
	}{Certificates: []certRecord{}}
	err := transaction(s.db, func(tx *sql.Tx) error {
		site, err := load[protocol.Site](tx, "site", r.PathValue("id"))
		if err != nil {
			return err
		}
		if site.HTTPSPort == 0 {
			return problem(409, "请先在服务中设置 HTTPS 监听")
		}
		result.CurrentCertificateID = site.CertificateID
		hosts := slices.Clone(site.Domains)
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.DesiredRevision == 0 || n.RetiredAt != nil || n.DetachPending {
				continue
			}
			snap, err := revision(tx, n.ID, n.DesiredRevision)
			if err != nil {
				return err
			}
			for _, active := range snap.Sites {
				if active.ID == site.ID && active.HTTPSPort != 0 {
					hosts = append(hosts, active.Domains...)
				}
			}
		}
		candidates, err := list[certRecord](tx, "certificate")
		if err != nil {
			return err
		}
		for _, cert := range candidates {
			if usableCert(cert, hosts) == nil {
				result.Certificates = append(result.Certificates, cert.view())
			}
		}
		return nil
	})
	return result, err
}

func (s *Server) switchServiceCertificates(_ http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Bindings []certificateBinding `json:"bindings"`
	}
	if err := read(r, &request); err != nil {
		return nil, err
	}
	if len(request.Bindings) == 0 || len(request.Bindings) > 100 {
		return nil, problem(400, "请选择 1 至 100 个服务与其证书")
	}

	result := certificateSwitchResult{Revisions: make(map[string]int64)}
	err := transaction(s.db, func(tx *sql.Tx) error {
		targets := make(map[string]certRecord, len(request.Bindings))
		certificates := make(map[string]certRecord)
		updated := make(map[string]bool)
		for _, binding := range request.Bindings {
			if binding.ServiceID == "" || binding.CertificateID == "" || targets[binding.ServiceID].ID != "" {
				return problem(400, "服务和证书不能为空，同一服务只能选择一次")
			}
			site, err := load[protocol.Site](tx, "site", binding.ServiceID)
			if err != nil {
				return err
			}
			if binding.ExpectedCertificateID != nil && *binding.ExpectedCertificateID != site.CertificateID {
				return problem(409, "服务 %s 的证书绑定已变更，请刷新后再切换", site.Name)
			}
			if site.HTTPSPort == 0 {
				return problem(409, "服务 %s 未设置 HTTPS 监听", site.Name)
			}
			if locks, err := siteLocks(tx, site.ID); err != nil {
				return err
			} else if len(locks) != 0 {
				return problem(409, "服务 %s：%s", site.Name, locks[0])
			}
			cert, exists := certificates[binding.CertificateID]
			if !exists {
				cert, err = load[certRecord](tx, "certificate", binding.CertificateID)
				if err != nil {
					return err
				}
				certificates[cert.ID] = cert
			}
			if err := usableCert(cert, site.Domains); err != nil {
				return problem(400, "服务 %s：%s", site.Name, err)
			}
			targets[site.ID] = cert
			if site.CertificateID != cert.ID {
				site.CertificateID = cert.ID
				if err := put(tx, "site", site.ID, site); err != nil {
					return err
				}
				updated[site.ID] = true
			}
		}
		if err := switchPublishedCertificates(tx, targets, updated, result.Revisions); err != nil {
			return err
		}
		result.Updated = len(updated)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for node := range result.Revisions {
		s.wake(node)
	}
	return result, nil
}

// Alter the certificate references in the already prepared Worker snapshots.
// Draft routing, site assignments and unrelated pending revisions stay untouched.
func switchPublishedCertificates(tx *sql.Tx, targets map[string]certRecord, updated map[string]bool, revisions map[string]int64) error {
	nodes, err := list[Node](tx, "node")
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.DesiredRevision == 0 || node.RetiredAt != nil || node.DetachPending {
			continue
		}
		snap, err := revision(tx, node.ID, node.DesiredRevision)
		if err != nil {
			return err
		}
		changed := make(map[string]certRecord)
		for i, site := range snap.Sites {
			cert, selected := targets[site.ID]
			if !selected || site.HTTPSPort == 0 || site.CertificateID == cert.ID {
				continue
			}
			snap.Sites[i].CertificateID = cert.ID
			updated[site.ID] = true
			changed[cert.ID] = cert
		}
		if len(changed) == 0 {
			continue
		}
		if err := guardMigration(tx, node.ID); err != nil {
			return err
		}
		used := make(map[string]bool)
		for _, site := range snap.Sites {
			if site.HTTPSPort > 0 {
				used[site.CertificateID] = true
			}
			if cert, ok := changed[site.CertificateID]; ok && site.HTTPSPort > 0 {
				if err := usableCert(cert, site.Domains); err != nil {
					return problem(400, "Worker %s 上的服务 %s：%s", node.Name, site.Name, err)
				}
			}
		}
		for _, cert := range changed {
			index := slices.IndexFunc(snap.Certificates, func(c protocol.Certificate) bool { return c.ID == cert.ID })
			payload := protocol.Certificate{ID: cert.ID, ChainPEM: cert.ChainPEM, KeyPEM: cert.KeyPEM}
			if index >= 0 {
				snap.Certificates[index] = payload
			} else {
				snap.Certificates = append(snap.Certificates, payload)
			}
		}
		snap.Certificates = slices.DeleteFunc(snap.Certificates, func(c protocol.Certificate) bool { return !used[c.ID] })
		if err := checkCapabilities(node, snap); err != nil {
			return err
		}
		if _, err := validateRendered(snap); err != nil {
			return err
		}
		if err := saveRevision(tx, &node, snap); err != nil {
			return err
		}
		revisions[node.ID] = node.DesiredRevision
	}
	return nil
}
