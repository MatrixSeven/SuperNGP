package master

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"super-ngp/internal/protocol"
)

// A target may remain queued while the machine is offline. Check it again on
// delivery. Allow HTTP-01 setup/cleanup on the exact running configuration so
// an expired certificate already in use can still be renewed.
func checkDispatch(db queryer, node Node, target protocol.Snapshot) error {
	if err := checkCapabilities(node, target); err != nil {
		return err
	}
	_, err := snapshotCertificates(target)
	if err == nil || node.AppliedRevision == 0 {
		return err
	}
	running, readErr := revision(db, node.ID, node.AppliedRevision)
	if readErr == nil && !slices.Equal(running.Challenges, target.Challenges) && sameRuntimeConfig(running, target) {
		return nil
	}
	return err
}

// Validate the actual frozen material, including every site sharing a key pair.
// The history selector passes certificates only to omit unrelated site bodies.
func snapshotCertificates(snap protocol.Snapshot) (time.Time, error) {
	var earliest time.Time
	hosts := make(map[string][]string)
	for _, site := range snap.Sites {
		if site.Enabled && site.HTTPSPort != 0 {
			hosts[site.CertificateID] = append(hosts[site.CertificateID], site.Domains...)
		}
	}
	for _, c := range snap.Certificates {
		l, err := leaf(certRecord{ChainPEM: c.ChainPEM, KeyPEM: c.KeyPEM})
		if err != nil {
			return earliest, problem(409, "证书 %s 与私钥无效或不匹配", c.ID)
		}
		if earliest.IsZero() || l.NotAfter.Before(earliest) {
			earliest = l.NotAfter.UTC()
		}
		if err := usableLeaf(l, hosts[c.ID]); err != nil {
			return earliest, problem(409, "证书 %s 无法应用：%s", c.ID, err)
		}
		delete(hosts, c.ID)
	}
	for id := range hosts {
		return earliest, problem(409, "缺少证书 %s 的历史材料", id)
	}
	return earliest, nil
}

func refreshSnapshotCertificates(db queryer, snap *protocol.Snapshot) error {
	for i, c := range snap.Certificates {
		record, err := load[certRecord](db, "certificate", c.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return problem(409, "历史版本含已删除的证书 %s，无法应用该版本", c.ID)
		}
		if err != nil {
			return err
		}
		snap.Certificates[i] = protocol.Certificate{ID: c.ID, ChainPEM: record.ChainPEM, KeyPEM: record.KeyPEM}
	}
	return nil
}
