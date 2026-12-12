package master

import (
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"net/http"
	"sort"
	"time"

	"super-ngp/internal/protocol"
)

type certificateDeployment struct {
	NodeID             string     `json:"nodeId"`
	NodeName           string     `json:"nodeName"`
	NodeStatus         string     `json:"nodeStatus"`
	State              string     `json:"state"`
	DesiredRevision    int64      `json:"desiredRevision"`
	AppliedRevision    int64      `json:"appliedRevision"`
	DesiredFingerprint string     `json:"desiredFingerprint,omitempty"`
	AppliedFingerprint string     `json:"appliedFingerprint,omitempty"`
	TargetFingerprint  string     `json:"targetFingerprint,omitempty"`
	AppliedExpiresAt   *time.Time `json:"appliedExpiresAt,omitempty"`
	LastCheckAt        *time.Time `json:"lastCheckAt,omitempty"`
	LastCheckOK        *bool      `json:"lastCheckOk,omitempty"`
	Error              string     `json:"error,omitempty"`
}

func snapshotOrEmpty(db queryer, node string, version int64) (protocol.Snapshot, error) {
	if version == 0 {
		return protocol.Snapshot{}, nil
	}
	return revision(db, node, version)
}

func certInSnapshot(snap protocol.Snapshot, id string) (protocol.Certificate, bool) {
	for _, c := range snap.Certificates {
		if c.ID == id {
			return c, true
		}
	}
	return protocol.Certificate{}, false
}

func certificateFingerprint(chain string) (string, *time.Time, error) {
	if chain == "" {
		return "", nil, nil
	}
	parsed, err := parseCertificateChain(chain)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(parsed.Raw)
	expires := parsed.NotAfter.UTC()
	return hex.EncodeToString(sum[:]), &expires, nil
}

func parseCertificateChain(chain string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(chain))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, problem(409, "证书链缺少 PEM 证书")
	}
	return x509.ParseCertificate(block.Bytes)
}

func (s *Server) certificateDeployments(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	result := []certificateDeployment{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		c, err := load[certRecord](tx, "certificate", id)
		if err != nil {
			return err
		}
		targetFP, _, err := certificateFingerprint(c.ChainPEM)
		if err != nil {
			return err
		}
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		drafts := map[string]bool{}
		for _, site := range sites {
			if site.Enabled && site.HTTPSPort > 0 && site.CertificateID == id {
				for _, target := range site.NodeIDs {
					drafts[target] = true
				}
			}
		}
		checks, err := list[certCheck](tx, "check:"+id)
		if err != nil {
			return err
		}
		checksByNode := map[string][]certCheck{}
		for _, ck := range checks {
			if ck.NodeID != "" {
				checksByNode[ck.NodeID] = append(checksByNode[ck.NodeID], ck)
			}
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, node := range nodes {
			desired, actual, err := revisionsForNode(tx, node)
			if err != nil {
				return err
			}
			desiredCert, hasDesired := certInSnapshot(desired, id)
			actualCert, hasActual := certInSnapshot(actual, id)
			if !hasDesired && !hasActual && !drafts[node.ID] {
				continue
			}
			row := certificateDeployment{NodeID: node.ID, NodeName: node.Name, NodeStatus: nodeStatus(node).Status,
				DesiredRevision: node.DesiredRevision, AppliedRevision: node.AppliedRevision, TargetFingerprint: targetFP}
			row.DesiredFingerprint, _, err = certificateFingerprint(desiredCert.ChainPEM)
			if err != nil {
				return err
			}
			row.AppliedFingerprint, row.AppliedExpiresAt, err = certificateFingerprint(actualCert.ChainPEM)
			if err != nil {
				return err
			}
			switch {
			case node.RetiredAt != nil:
				row.State = "retired"
			case node.DetachPending:
				row.State = "detaching"
			case node.recovering():
				row.State = "deferred"
			case !hasDesired && !hasActual:
				row.State = "draft"
			case !hasDesired:
				row.State = "removing"
			case row.DesiredFingerprint != targetFP:
				row.State = "outdated"
			case row.AppliedFingerprint == targetFP:
				row.State = "applied"
			case node.AttemptedRevision == node.DesiredRevision && node.ApplyError != "":
				row.State, row.Error = "failed", node.ApplyError
			default:
				row.State = "pending"
			}
			// Include only probes that correspond to the node's current certificate
			// binding and finish time. A probe of a previous port does not count.
			for _, check := range checksByNode[node.ID] {
				if check.Address != node.Address || !hasDesired || !snapshotChecksDomain(desired, id, check.Domain, check.Port) {
					continue
				}
				if check.OK && check.Fingerprint != row.AppliedFingerprint {
					continue
				}
				if row.LastCheckAt == nil || check.Time.After(*row.LastCheckAt) {
					row.LastCheckAt, row.LastCheckOK = &check.Time, &check.OK
				}
			}
			result = append(result, row)
		}
		return nil
	})
	sort.SliceStable(result, func(i, j int) bool { return result[i].NodeName < result[j].NodeName })
	return result, err
}

func snapshotChecksDomain(snap protocol.Snapshot, certID, domain string, port int) bool {
	for _, site := range snap.Sites {
		if site.CertificateID == certID && site.HTTPSPort == port {
			for _, configured := range site.Domains {
				if configured == domain {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) syncIssuedCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	revisions := map[string]int64{}
	deferred := []string{}
	var changed []string
	err := transaction(s.db, func(tx *sql.Tx) error {
		c, err := load[certRecord](tx, "certificate", id)
		if err != nil {
			return err
		}
		l, err := leaf(c)
		if err != nil {
			return problem(409, "当前证书不可同步：证书与私钥无效或不匹配")
		}
		if err := usableLeaf(l, c.Domains); err != nil {
			return problem(409, "当前证书不可同步：%s", err)
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if node.RetiredAt != nil || node.DetachPending {
				continue
			}
			snap, err := snapshotOrEmpty(tx, node.ID, node.DesiredRevision)
			if err != nil {
				return err
			}
			for i, deployed := range snap.Certificates {
				if deployed.ID != id {
					continue
				}
				if node.recovering() {
					deferred = append(deferred, node.ID)
					break
				}
				revisions[node.ID] = node.DesiredRevision
				if deployed.ChainPEM == c.ChainPEM && deployed.KeyPEM == c.KeyPEM && (node.AttemptedRevision != node.DesiredRevision || node.ApplyError == "") {
					break
				}
				if err := guardMigration(tx, node.ID); err != nil {
					return err
				}
				for _, site := range snap.Sites {
					if site.CertificateID == id {
						if err := usableLeaf(l, site.Domains); err != nil {
							return problem(409, "服务 %s：%s", site.Name, err)
						}
					}
				}
				snap.Certificates[i] = protocol.Certificate{ID: id, ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM}
				if err := saveRevision(tx, &node, snap); err != nil {
					return err
				}
				revisions[node.ID] = node.DesiredRevision
				changed = append(changed, node.ID)
				break
			}
		}
		if len(revisions) == 0 && len(deferred) == 0 {
			return problem(409, "没有已发布的站点引用此证书，请先将证书绑定到服务再发布")
		}
		return nil
	})
	if err == nil {
		s.wake(changed...)
	}
	return map[string]any{"revisions": revisions, "updated": len(changed), "deferred": deferred}, err
}
