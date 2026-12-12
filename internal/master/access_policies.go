package master

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

const accessPolicyKind = "access-policy"

func (s *Server) accessPolicyRoutes() {
	s.conditionalRoute("GET /api/access-policies", func(http.ResponseWriter, *http.Request) (any, error) {
		return list[protocol.AccessPolicy](s.db, accessPolicyKind)
	})
	s.route("POST /api/access-policies", true, s.saveAccessPolicy)
	s.route("PUT /api/access-policies/{id}", true, s.saveAccessPolicy)
	s.route("DELETE /api/access-policies/{id}", true, s.deleteAccessPolicy)
}

func (s *Server) saveAccessPolicy(_ http.ResponseWriter, r *http.Request) (any, error) {
	var policy protocol.AccessPolicy
	if err := read(r, &policy); err != nil {
		return nil, err
	}
	policy, err := worker.NormalizeAccessPolicy(policy)
	if err != nil {
		return nil, problem(400, "%s", err)
	}
	err = transaction(s.db, func(tx *sql.Tx) error {
		id, err := objectID(tx, r, accessPolicyKind)
		if err != nil {
			return err
		}
		policy.ID, policy.UpdatedAt = id, time.Now().UTC().Format(time.RFC3339Nano)
		return put(tx, accessPolicyKind, id, policy)
	})
	return policy, err
}

func (s *Server) deleteAccessPolicy(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	err := transaction(s.db, func(tx *sql.Tx) error {
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		var used []string
		for _, site := range sites {
			if slices.Contains(site.AccessPolicyIDs(), id) {
				used = append(used, site.Name)
			}
		}
		if len(used) != 0 {
			slices.Sort(used)
			return problem(409, "以下服务仍引用策略组：%s", strings.Join(used, "、"))
		}
		return remove(tx, accessPolicyKind, id)
	})
	return ok(), err
}

func collectAccessPolicies(db queryer, snap *protocol.Snapshot, site protocol.Site, seen map[string]bool) error {
	if site.AccessPolicyID != "" && site.IPAccess != nil {
		return problem(409, "服务 %s 已启用独立 IP 规则，请先关闭独立规则再选择站点策略组", site.Name)
	}
	for _, id := range site.AccessPolicyIDs() {
		if seen[id] {
			continue
		}
		policy, err := snapshotRef[protocol.AccessPolicy](db, accessPolicyKind, id)
		if errors.Is(err, sql.ErrNoRows) {
			return problem(400, "服务 %s 引用的访问控制策略不存在", site.Name)
		}
		if err != nil {
			return err
		}
		snap.AccessPolicies = append(snap.AccessPolicies, policy)
		seen[id] = true
	}
	return nil
}

func pruneAccessPolicies(snap *protocol.Snapshot) {
	used := make(map[string]bool)
	for _, site := range snap.Sites {
		for _, id := range site.AccessPolicyIDs() {
			used[id] = true
		}
	}
	snap.AccessPolicies = slices.DeleteFunc(slices.Clone(snap.AccessPolicies), func(policy protocol.AccessPolicy) bool {
		return !used[policy.ID]
	})
}
