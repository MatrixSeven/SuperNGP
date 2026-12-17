package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type serviceDeployment struct {
	NodeID              string              `json:"nodeId"`
	NodeName            string              `json:"nodeName"`
	NodeStatus          string              `json:"nodeStatus"`
	Assigned            bool                `json:"assigned"`
	Status              string              `json:"status"`
	DesiredRevision     int64               `json:"desiredRevision"`
	AppliedRevision     int64               `json:"appliedRevision"`
	AttemptedRevision   int64               `json:"attemptedRevision"`
	ApplyError          string              `json:"applyError,omitempty"`
	DesiredPresent      bool                `json:"desiredPresent"`
	AppliedPresent      bool                `json:"appliedPresent"`
	Unconfirmed         bool                `json:"unconfirmed"`
	DraftMatchesDesired bool                `json:"draftMatchesDesired"`
	DraftMatchesApplied bool                `json:"draftMatchesApplied"`
	DraftError          string              `json:"draftError,omitempty"`
	DesiredSite         *protocol.Site      `json:"desiredSite,omitempty"`
	AppliedSite         *protocol.Site      `json:"appliedSite,omitempty"`
	AppliedUpstreams    []protocol.Upstream `json:"appliedUpstreams,omitempty"`
}
type serviceStatus struct {
	ServiceID   string              `json:"serviceId"`
	Enabled     bool                `json:"enabled"`
	CanDelete   bool                `json:"canDelete"`
	Blockers    []string            `json:"blockers"`
	Deployments []serviceDeployment `json:"deployments"`
}
type retirement struct {
	NodeID    string   `json:"nodeId"`
	CanRetire bool     `json:"canRetire"`
	Retired   bool     `json:"retired"`
	Blockers  []string `json:"blockers"`
}

func (s *Server) lifecycleRoutes() {
	s.route("GET /api/services/deployments", true, s.deploymentSummaries)
	s.route("GET /api/services/{id}/deployments", true, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var res serviceStatus
		err := transaction(s.db, func(tx *sql.Tx) error {
			var e error
			res, e = deployments(tx, r.PathValue("id"))
			return e
		})
		if err != nil {
			return nil, err
		}
		if r.URL.Query().Get("view") == "summary" {
			for _, row := range res.Deployments {
				if row.AppliedSite != nil {
					row.AppliedSite.ManagedIngress = nil
					row.AppliedSite.LocalIngress = ""
				}
				if row.DesiredSite != nil {
					row.DesiredSite.ManagedIngress = nil
					row.DesiredSite.LocalIngress = ""
				}
			}
			return conditionalJSON(w, r, res)
		}
		return res, nil
	})
	s.route("POST /api/services/{id}/unpublish", true, s.unpublishService)
	s.route("DELETE /api/services/{id}", true, s.deleteService)
	s.route("GET /api/nodes/{id}/retirement", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var res retirement
		err := transaction(s.db, func(tx *sql.Tx) error {
			n, e := load[Node](tx, "node", r.PathValue("id"))
			if e != nil {
				return e
			}
			res, e = retirementStatus(tx, n)
			return e
		})
		return res, err
	})
	s.route("POST /api/nodes/{id}/retire", true, s.retireNode)
	s.route("POST /api/nodes/{id}/detach", true, s.detachNode)
	s.route("PUT /api/certificates/{id}/ingress", true, s.editCertificateIngress)
}
func activeNode(db queryer, id string) (Node, error) {
	n, e := load[Node](db, "node", id)
	if e == nil && n.RetiredAt != nil {
		return n, problem(409, "Worker %s 已退役", n.Name)
	}
	if e == nil && n.DetachPending {
		return n, problem(409, "机器 %s 正在解除管理", n.Name)
	}
	return n, e
}
func revisionsForNode(db queryer, n Node) (desired, applied protocol.Snapshot, err error) {
	if n.DesiredRevision > 0 {
		desired, err = revision(db, n.ID, n.DesiredRevision)
		if err != nil {
			return
		}
	}
	if n.AppliedRevision == n.DesiredRevision {
		return desired, desired, nil
	}
	if n.AppliedRevision > 0 {
		applied, err = revision(db, n.ID, n.AppliedRevision)
	}
	return
}

// A Worker can receive R2 and activate it before it reports the receipt. If
// R3 has since removed the service, its absence in R3 and R1 proves nothing
// until the Worker confirms a newer configuration. Never-enrolled nodes
// could not have received R2.
func outstandingRevision(db queryer, n Node, siteID string) (bool, error) {
	if n.recovering() {
		return true, nil
	}
	if n.OS == "" || n.DesiredRevision <= n.AppliedRevision {
		return false, nil
	}
	query := `SELECT EXISTS(SELECT 1 FROM revisions r WHERE r.worker=? AND r.id>? AND r.id<? AND `
	args := []any{n.ID, n.AppliedRevision, n.DesiredRevision}
	if siteID == "" {
		query += `(json_array_length(CAST(r.body AS TEXT),'$.sites')>0 OR json_array_length(CAST(r.body AS TEXT),'$.streams')>0 OR json_array_length(CAST(r.body AS TEXT),'$.challenges')>0))`
	} else {
		query += `EXISTS(SELECT 1 FROM json_each(CAST(r.body AS TEXT),'$.sites') x WHERE json_extract(x.value,'$.id')=?))`
		args = append(args, siteID)
	}
	var yes bool
	err := db.QueryRow(query, args...).Scan(&yes)
	return yes, err
}
func filterSites(snap protocol.Snapshot, include func(protocol.Site) bool) protocol.Snapshot {
	var sites []protocol.Site
	certs := map[string]bool{}
	ups := map[string]bool{}
	for _, site := range snap.Sites {
		if !include(site) {
			continue
		}
		sites = append(sites, site)
		if site.HTTPSPort > 0 {
			certs[site.CertificateID] = true
		}
		for _, route := range site.Routes {
			ups[route.UpstreamID] = true
		}
	}
	snap.Sites = sites
	snap.Certificates = slices.DeleteFunc(slices.Clone(snap.Certificates), func(c protocol.Certificate) bool { return !certs[c.ID] })
	snap.Upstreams = slices.DeleteFunc(slices.Clone(snap.Upstreams), func(u protocol.Upstream) bool { return !ups[u.ID] })
	pruneAccessPolicies(&snap)
	return snap
}
func siteProjection(snap protocol.Snapshot, id string) protocol.Snapshot {
	result := filterSites(snap, func(s protocol.Site) bool { return s.ID == id })
	// A per-service comparison excludes instance-wide logging and ACME jobs.
	result.LogPolicy = protocol.LogPolicy{}
	result.Streams = nil
	result.Challenges = nil
	result.BlockedSources = nil
	result.BlacklistExemptHosts = nil
	return result
}
func siteLocks(db queryer, siteID string) ([]string, error) {
	blockers := []string{}
	migrations, e := list[migration](db, "migration")
	if e != nil {
		return nil, e
	}
	for _, m := range migrations {
		if (activeMigration(m) || m.Status == "committed") && slices.Contains(m.SiteIDs, siteID) {
			blockers = append(blockers, "请先结束迁移 "+m.ID)
		}
	}
	certs, e := list[certRecord](db, "certificate")
	if e != nil {
		return nil, e
	}
	for _, c := range certs {
		if c.SiteID == siteID && c.AutoPublish == "pending" {
			blockers = append(blockers, "请先处理站点自动签发任务 "+c.Name)
		}
	}
	return blockers, nil
}

type deploymentWorker struct {
	node             Node
	desired, applied protocol.Snapshot
}

func deploymentWorkers(db queryer) ([]deploymentWorker, error) {
	nodes, err := list[Node](db, "node")
	if err != nil {
		return nil, err
	}
	workers := make([]deploymentWorker, 0, len(nodes))
	for _, node := range nodes {
		if node.RetiredAt != nil {
			continue
		}
		d, a, err := revisionsForNode(db, node)
		if err != nil {
			return nil, err
		}
		workers = append(workers, deploymentWorker{node, d, a})
	}
	return workers, nil
}

func deployments(db queryer, id string) (serviceStatus, error) {
	workers, err := deploymentWorkers(db)
	if err != nil {
		return serviceStatus{}, err
	}
	return serviceDeploymentStatus(db, id, workers)
}

func (s *Server) deploymentSummaries(w http.ResponseWriter, r *http.Request) (any, error) {
	type rowSummary struct {
		serviceDeployment
		AppliedSite *domainDeploymentSite `json:"appliedSite,omitempty"`
		DesiredSite *domainDeploymentSite `json:"desiredSite,omitempty"`
	}
	type summary struct {
		ServiceID   string       `json:"serviceId"`
		Deployments []rowSummary `json:"deployments"`
	}
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(ids) > 20 || slices.ContainsFunc(ids, func(id string) bool { return id == "" || len(id) > 64 }) {
		return nil, problem(400, "请选择 1 到 20 个服务")
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := make([]summary, 0, len(ids))
	err := transaction(s.db, func(tx *sql.Tx) error {
		workers, err := deploymentWorkers(tx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			status, err := serviceDeploymentStatus(tx, id, workers)
			if errors.Is(err, sql.ErrNoRows) {
				continue // A service may have been deleted since the inventory loaded.
			}
			if err != nil {
				return err
			}
			rows := make([]rowSummary, 0, len(status.Deployments))
			for _, row := range status.Deployments {
				if row.Assigned || row.DesiredPresent || row.AppliedPresent || row.Unconfirmed {
					row.AppliedUpstreams = nil
					rows = append(rows, rowSummary{row, deploymentDomainState(row.AppliedSite), deploymentDomainState(row.DesiredSite)})
				}
			}
			out = append(out, summary{id, rows})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return conditionalJSON(w, r, out)
}

type domainDeploymentSite struct {
	Domains         []string `json:"domains"`
	DisabledDomains []string `json:"disabledDomains,omitempty"`
	Enabled         bool     `json:"enabled"`
}

func deploymentDomainState(site *protocol.Site) *domainDeploymentSite {
	if site == nil {
		return nil
	}
	return &domainDeploymentSite{Domains: site.Domains, DisabledDomains: site.DisabledDomains, Enabled: site.Enabled}
}

func serviceDeploymentStatus(db queryer, id string, workers []deploymentWorker) (serviceStatus, error) {
	site, e := load[protocol.Site](db, "site", id)
	if e != nil {
		return serviceStatus{}, e
	}
	locks, e := siteLocks(db, id)
	if e != nil {
		return serviceStatus{}, e
	}
	result := serviceStatus{ServiceID: id, Enabled: site.Enabled, Blockers: locks, Deployments: []serviceDeployment{}}
	for _, entry := range workers {
		n := entry.node
		d, a := siteProjection(entry.desired, id), siteProjection(entry.applied, id)
		row := serviceDeployment{
			NodeID: n.ID, NodeName: n.Name, NodeStatus: nodeStatus(n).Status,
			Assigned:        slices.Contains(site.NodeIDs, n.ID),
			DesiredRevision: n.DesiredRevision, AppliedRevision: n.AppliedRevision,
			AttemptedRevision: n.AttemptedRevision, ApplyError: n.ApplyError,
			DesiredPresent: len(d.Sites) > 0, AppliedPresent: len(a.Sites) > 0,
		}
		if row.DesiredPresent {
			row.DesiredSite = &d.Sites[0]
		}
		if row.AppliedPresent {
			row.AppliedSite = &a.Sites[0]
			row.AppliedUpstreams = a.Upstreams
		}
		if !row.DesiredPresent && !row.AppliedPresent {
			row.Unconfirmed, e = outstandingRevision(db, n, id)
			if e != nil {
				return result, e
			}
		}
		var draft protocol.Snapshot
		if row.Assigned && site.Enabled {
			draft, e = buildSelected(db, n.ID, []string{id})
			if e != nil {
				var ae *apiError
				if !errors.As(e, &ae) {
					return result, e
				}
				row.DraftError = ae.message
			} else {
				draft = siteProjection(draft, id)
			}
		}
		if row.DraftError == "" {
			row.DraftMatchesDesired = sameRuntimeConfig(draft, d)
			row.DraftMatchesApplied = sameRuntimeConfig(draft, a)
		}
		switch {
		case (!row.Assigned || !site.Enabled || !row.DesiredPresent) && (row.DesiredPresent || row.AppliedPresent || row.Unconfirmed):
			row.Status = "removal_pending"
		case row.DraftError != "" || !row.DraftMatchesDesired:
			row.Status = "draft"
		case row.DesiredPresent && !row.DraftMatchesApplied:
			row.Status = "queued"
		case row.AppliedPresent:
			row.Status = "applied"
		default:
			row.Status = "not-active"
		}
		switch {
		case row.DesiredPresent:
			result.Blockers = append(result.Blockers, n.Name+" 的目标配置仍含该服务")
		case row.AppliedPresent:
			result.Blockers = append(result.Blockers, n.Name+" 的已生效配置仍含该服务")
		case row.Unconfirmed:
			result.Blockers = append(result.Blockers, n.Name+" 尚未确认移除历史下发配置")
		}
		result.Deployments = append(result.Deployments, row)
	}
	result.CanDelete = len(result.Blockers) == 0
	return result, nil
}
func (s *Server) deleteService(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	e := transaction(s.db, func(tx *sql.Tx) error {
		res, e := deployments(tx, id)
		if e != nil {
			return e
		}
		if !res.CanDelete {
			return problem(409, "暂不能删除服务：%s", strings.Join(res.Blockers, "，"))
		}
		if err := storeTagBinding(tx, tagBinding{Kind: "site", ID: id}); err != nil {
			return err
		}
		if err := storeDomainNotes(tx, id, nil); err != nil {
			return err
		}
		return remove(tx, "site", id)
	})
	return ok(), e
}
func (s *Server) unpublishService(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	changes := map[string]int64{}
	var wake []string
	err := transaction(s.db, func(tx *sql.Tx) error {
		site, e := load[protocol.Site](tx, "site", id)
		if e != nil {
			return e
		}
		locks, e := siteLocks(tx, id)
		if e != nil {
			return e
		}
		if len(locks) > 0 {
			return problem(409, "%s", strings.Join(locks, "，"))
		}
		nodes, e := list[Node](tx, "node")
		if e != nil {
			return e
		}
		for _, n := range nodes {
			if n.RetiredAt != nil || n.DetachPending {
				continue
			}
			d, a, e := revisionsForNode(tx, n)
			if e != nil {
				return e
			}
			contains := func(s protocol.Site) bool { return s.ID == id }
			present := slices.ContainsFunc(d.Sites, contains)
			applied := slices.ContainsFunc(a.Sites, contains)
			if !present && !applied {
				pending, e := outstandingRevision(tx, n, id)
				if e != nil {
					return e
				}
				if !pending {
					continue
				}
			}
			wake = append(wake, n.ID)
			// A removal already in flight can complete without another revision.
			if !present && (n.AttemptedRevision != n.DesiredRevision || n.ApplyError == "") {
				continue
			}
			if e = guardMigration(tx, n.ID); e != nil {
				return e
			}
			clean := filterSites(d, func(v protocol.Site) bool { return v.ID != id })
			if e = saveRevision(tx, &n, clean); e != nil {
				return e
			}
			changes[n.ID] = n.DesiredRevision
		}
		site.Enabled = false
		return put(tx, "site", id, site)
	})
	if err == nil {
		s.wake(wake...)
	}
	return map[string]any{"revisions": changes}, err
}
func retirementStatus(db queryer, n Node) (retirement, error) {
	res := retirement{NodeID: n.ID, Retired: n.RetiredAt != nil && !n.Detached, Blockers: []string{}}
	if res.Retired {
		res.CanRetire = true
		return res, nil
	}
	if n.DetachPending {
		res.Blockers = append(res.Blockers, "请先等待机器解除管理完成")
	}
	streams, e := list[streamDraft](db, "stream")
	if e != nil {
		return res, e
	}
	for _, stream := range streams {
		if stream.NodeID == n.ID {
			res.Blockers = append(res.Blockers, "请先移除四层入口 "+stream.Name+" 的机器绑定")
		}
	}
	if n.recovering() && !n.recoveryRevoked() {
		res.Blockers = append(res.Blockers, "Worker 正在恢复对账，实际运行配置尚未确认")
	}
	sites, e := list[protocol.Site](db, "site")
	if e != nil {
		return res, e
	}
	for _, site := range sites {
		if slices.Contains(site.NodeIDs, n.ID) {
			res.Blockers = append(res.Blockers, "请从站点 "+site.Name+" 的部署分配中移除此 Worker")
		}
		for _, route := range site.Routes {
			if _, ok := route.StaticPaths[n.ID]; ok {
				res.Blockers = append(res.Blockers, fmt.Sprintf("移除站点 %s 路由 %s 的静态目录映射", site.Name, route.Path))
			}
		}
	}
	if !n.Detached && !n.recoveryRevoked() {
		d, a, e := revisionsForNode(db, n)
		if e != nil {
			return res, e
		}
		if len(d.Sites) > 0 || len(a.Sites) > 0 {
			res.Blockers = append(res.Blockers, "节点目标配置或已生效配置仍在承载站点，请先下线或迁移并确认生效")
		}
		if len(d.Streams) > 0 || len(a.Streams) > 0 {
			res.Blockers = append(res.Blockers, "节点仍在承载四层入口，请先发布移除配置并确认生效")
		}
		if len(d.Challenges) > 0 || len(a.Challenges) > 0 {
			res.Blockers = append(res.Blockers, "节点仍在提供 HTTP-01 验证配置，请等待清理生效")
		}
		if len(d.Sites)+len(a.Sites)+len(d.Challenges)+len(a.Challenges) == 0 {
			pending, e := outstandingRevision(db, n, "")
			if e != nil {
				return res, e
			}
			if pending {
				res.Blockers = append(res.Blockers, "Worker 尚未确认历史下发的站点或验证配置已移除")
			}
		}
	}
	ups, e := list[protocol.Upstream](db, "upstream")
	if e != nil {
		return res, e
	}
	for _, u := range ups {
		_, override := u.NodeServers[n.ID]
		if slices.Contains(u.NodeIDs, n.ID) || override {
			res.Blockers = append(res.Blockers, "移除上游 "+u.Name+" 对此 Worker 的绑定或后端覆盖")
		}
	}
	ms, e := list[migration](db, "migration")
	if e != nil {
		return res, e
	}
	for _, m := range ms {
		if (activeMigration(m) || m.Status == "committed") && (m.SourceID == n.ID || m.TargetID == n.ID) {
			res.Blockers = append(res.Blockers, "请先结束迁移 "+m.ID)
		}
	}
	cs, e := list[certRecord](db, "certificate")
	if e != nil {
		return res, e
	}
	for _, c := range cs {
		if c.Status != "cancelled" && slices.Contains(c.HTTP01NodeIDs, n.ID) {
			res.Blockers = append(res.Blockers, "调整证书 "+c.Name+" 的 HTTP-01 入口 Worker")
		}
	}
	jobs, e := activeNodeCertificateJobs(db, n.ID)
	for _, id := range jobs {
		res.Blockers = append(res.Blockers, "请等待 HTTP-01 签发任务 "+id+" 完成")
	}
	res.CanRetire = len(res.Blockers) == 0
	return res, e
}

func activeNodeCertificateJobs(db queryer, id string) ([]string, error) {
	var ids []string
	rows, e := db.Query("SELECT worker,body FROM http01_jobs WHERE status='active'")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var signer string
		var raw []byte
		if e = rows.Scan(&signer, &raw); e != nil {
			return nil, e
		}
		var job http01Job
		if e = json.Unmarshal(raw, &job); e != nil {
			return nil, e
		}
		involved := signer == id
		for _, ids := range job.Ingress {
			if slices.Contains(ids, id) {
				involved = true
				break
			}
		}
		if involved {
			ids = append(ids, job.ID)
		}
	}
	return ids, rows.Err()
}
func (s *Server) retireNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct{ LocalUninstalled bool }
	if r.ContentLength != 0 {
		if err := read(r, &in); err != nil {
			return nil, err
		}
	}
	var n Node
	e := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		n, err = load[Node](tx, "node", r.PathValue("id"))
		if err != nil {
			return err
		}
		if n.RetiredAt != nil && !n.Detached {
			return nil
		}
		if (n.Detached || n.recoveryRevoked()) && !in.LocalUninstalled {
			return problem(409, "请先确认机器已停止托管服务并完成本机卸载")
		}
		res, e := retirementStatus(tx, n)
		if e != nil {
			return e
		}
		if !res.CanRetire {
			return problem(409, "暂不能退役：%s", strings.Join(res.Blockers, "，"))
		}
		if _, e = tx.Exec("DELETE FROM auth WHERE worker=?", n.ID); e != nil {
			return e
		}
		at := time.Now().UTC()
		n.RetiredAt = &at
		n.Detached = false
		if n.recoveryRevoked() {
			n.Recovery = nil
		}
		n.Status = "retired"
		return put(tx, "node", n.ID, n)
	})
	if e == nil {
		s.wake(n.ID)
	}
	return n, e
}
func (s *Server) editCertificateIngress(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		IDs *[]string `json:"http01NodeIds"`
	}
	if e := read(r, &in); e != nil {
		return nil, e
	}
	if in.IDs == nil {
		return nil, problem(400, "请指定 http01NodeIds")
	}
	var c certRecord
	e := transaction(s.db, func(tx *sql.Tx) error {
		var e error
		c, e = load[certRecord](tx, "certificate", r.PathValue("id"))
		if e != nil {
			return e
		}
		if c.Challenge != "http-01" {
			return problem(400, "仅 HTTP-01 证书可配置入口 Worker")
		}
		var used bool
		if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM http01_jobs WHERE certificate=? AND status='active')", c.ID).Scan(&used); e != nil {
			return e
		}
		if used {
			return activeHTTPJob
		}
		c.HTTP01NodeIDs = *in.IDs
		if len(c.HTTP01NodeIDs) > 0 {
			nodes, e := list[Node](tx, "node")
			if e != nil {
				return e
			}
			if _, e = challengeIngress(tx, c, nodes); e != nil {
				return e
			}
		}
		return put(tx, "certificate", c.ID, c)
	})
	return c.view(), e
}
