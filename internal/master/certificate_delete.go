package master

import (
	"database/sql"
	"net/http"

	"super-ngp/internal/protocol"
)

func (s *Server) deleteCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.issueMu.Lock()
	defer s.issueMu.Unlock()
	if s.issuing[id] {
		return nil, problem(409, "请等待签发任务结束后再删除")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		c, err := load[certRecord](tx, "certificate", id)
		if err != nil {
			return err
		}
		// Inline credentials are the only handle to the unfinished TXT cleanup.
		if c.Challenge == "dns-01" && c.DomainID == "" {
			var pending bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM objects WHERE kind=? AND json_extract(body,'$.certificateId')=?)", dnsCleanupKind, id).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return problem(409, "DNS-01 临时验证记录正在清理，请稍后再删除证书")
			}
		}
		var active bool
		err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM http01_jobs WHERE certificate=? AND status='active')", id).Scan(&active)
		if err != nil {
			return err
		}
		if active || c.Status == "queued" || c.Status == "issuing" || (c.Status == "issued" && c.AutoPublish == "pending") {
			return problem(409, "请等待签发或自动部署结束后再删除")
		}
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		for _, site := range sites {
			if site.CertificateID == id {
				return problem(409, "服务 %s 仍绑定此证书，请先解除关联并发布", site.Name)
			}
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.RetiredAt != nil {
				continue
			}
			// Retain material used by an applied or in-flight configuration.
			// A recovering Worker may still be serving a release from before the restored backup.
			var used bool
			if err := tx.QueryRow(`SELECT EXISTS(
				SELECT 1 FROM revisions r, json_each(CAST(r.body AS TEXT), '$.certificates') c
				WHERE r.worker=? AND (r.id IN (?, ?) OR (? AND r.id BETWEEN ? AND ?) OR ?)
				AND json_extract(c.value, '$.id')=?
			)`, n.ID, n.AppliedRevision, n.DesiredRevision, n.OS != "", n.AppliedRevision, n.DesiredRevision, n.recovering(), id).Scan(&used); err != nil {
				return err
			}
			if used {
				return problem(409, "Worker %s 的已生效或待确认配置仍使用此证书", n.Name)
			}
		}
		if _, err := tx.Exec("DELETE FROM http01_challenges WHERE job IN (SELECT id FROM http01_jobs WHERE certificate=?)", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM http01_jobs WHERE certificate=?", id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM objects WHERE (kind IN ('public-probe','site-tls-plan') AND id=?)
			OR kind=? OR (kind='site-tls-current' AND CAST(body AS TEXT)=json_quote(?))`, id, "check:"+id, id); err != nil {
			return err
		}
		return remove(tx, "certificate", id)
	})
	return ok(), err
}
