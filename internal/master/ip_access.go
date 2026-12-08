package master

import (
	"database/sql"
	"net/http"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

func (s *Server) saveIPAccess(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Policy  *protocol.IPAccess `json:"policy"`
		Publish bool               `json:"publish"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	policy, err := worker.NormalizeIPAccess(in.Policy)
	if err != nil {
		return nil, problem(400, "%s", err)
	}
	changed := []string{}
	revisions := map[string]int64{}
	err = transaction(s.db, func(tx *sql.Tx) error {
		site, err := load[protocol.Site](tx, "site", r.PathValue("id"))
		if err != nil {
			return err
		}
		if policy != nil && site.AccessPolicyID != "" {
			return problem(409, "请先解除站点的访问控制策略组再启用独立 IP 规则")
		}
		site.IPAccess = policy
		if in.Publish {
			nodes, err := list[Node](tx, "node")
			if err != nil {
				return err
			}
			for _, node := range nodes {
				if node.RetiredAt != nil || node.DetachPending || node.DesiredRevision == 0 {
					continue
				}
				snap, err := revision(tx, node.ID, node.DesiredRevision)
				if err != nil {
					return err
				}
				for i := range snap.Sites {
					if snap.Sites[i].ID != site.ID || !snap.Sites[i].Enabled {
						continue
					}
					if err := guardMigration(tx, node.ID); err != nil {
						return err
					}
					// Patch only the policy in each published snapshot. Unrelated
					// drafts, ingress challenges and node-local settings stay as published.
					if policy != nil && snap.Sites[i].AccessPolicyID != "" {
						return problem(409, "请先发布移除站点策略组的版本，再下发独立 IP 规则")
					}
					snap.Sites[i].IPAccess = policy
					if err := checkCapabilities(node, snap); err != nil {
						return err
					}
					if err := saveRevision(tx, &node, snap); err != nil {
						return err
					}
					revisions[node.ID] = node.DesiredRevision
					changed = append(changed, node.ID)
					break
				}
			}
			if len(changed) == 0 {
				return problem(409, "此服务尚无已发布的 Worker，可先保存规则草稿")
			}
		}
		return put(tx, "site", site.ID, site)
	})
	if err == nil {
		s.wake(changed...)
	}
	return map[string]any{"revisions": revisions}, err
}
