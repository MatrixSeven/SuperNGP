package master

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const (
	workerLongPoll      = 18 * time.Second
	metricsCatchUpAfter = time.Minute
)

type Node struct {
	DynamicBanTag        string                    `json:"dynamicBanTag,omitempty"`
	Recovery             *nodeRecovery             `json:"recovery,omitempty"`
	RetiredAt            *time.Time                `json:"retiredAt,omitempty"`
	DetachRequestedAt    *time.Time                `json:"detachRequestedAt,omitempty"`
	DetachPending        bool                      `json:"detachPending,omitempty"`
	Detached             bool                      `json:"detached,omitempty"`
	ID                   string                    `json:"id"`
	Name                 string                    `json:"name"`
	Address              string                    `json:"address"`
	Status               string                    `json:"status"`
	Hostname             string                    `json:"hostname"`
	OS                   string                    `json:"os"`
	Arch                 string                    `json:"arch"`
	Version              string                    `json:"version"`
	Capabilities         []string                  `json:"capabilities"`
	NginxVersion         string                    `json:"nginxVersion"`
	NginxReleaseID       string                    `json:"nginxReleaseId,omitempty"`
	NginxPreviousVersion string                    `json:"nginxPreviousVersion,omitempty"`
	NginxUpgrade         *protocol.NginxUpgrade    `json:"nginxUpgrade,omitempty"`
	DesiredRevision      int64                     `json:"desiredRevision"`
	AppliedRevision      int64                     `json:"appliedRevision"`
	AttemptedRevision    int64                     `json:"attemptedRevision"`
	ApplyError           string                    `json:"applyError"`
	LastSeen             time.Time                 `json:"lastSeen,omitempty"`
	ReleaseID            string                    `json:"releaseId,omitempty"`
	ExpectedVersion      string                    `json:"expectedVersion,omitempty"`
	UpgradeAttempt       string                    `json:"upgradeAttempt,omitempty"`
	UpgradeStartedAt     *time.Time                `json:"upgradeStartedAt,omitempty"`
	UpgradeStatus        string                    `json:"upgradeStatus,omitempty"`
	UpgradeError         string                    `json:"upgradeError,omitempty"`
	UpgradeTransfer      *protocol.ReleaseTransfer `json:"upgradeTransfer,omitempty"`
	RequestsPerSecond    *float64                  `json:"requestsPerSecond"`
	Metrics              *protocol.Metrics         `json:"metrics,omitempty"`
}

func machineID(n Node) string {
	for _, value := range []string{n.Hostname, n.Address} {
		name := strings.TrimSuffix(strings.TrimSpace(value), ".")
		switch strings.ToLower(name) {
		case "", "localhost", "localhost.localdomain", "localhost6", "localhost6.localdomain6":
			continue
		}
		ip := net.ParseIP(name)
		if ip == nil || (!ip.IsLoopback() && !ip.IsUnspecified()) {
			return name
		}
	}
	return n.ID
}

func nodeStatus(n Node) Node {
	n.settleWorkerUpgrade()
	if n.RetiredAt != nil {
		n.Status = "retired"
		return n
	}
	if n.LastSeen.IsZero() && n.recovering() {
		n.Status = "offline"
		return n
	}
	if n.LastSeen.IsZero() {
		n.Status = "pending"
	} else if time.Since(n.LastSeen) > 90*time.Second {
		n.Status = "offline"
	} else {
		n.Status = "online"
	}
	return n
}
func validateAddress(a string) bool {
	if a == "" {
		return true
	}
	if net.ParseIP(a) != nil {
		return true
	}
	return domainOK(a, false)
}
func (s *Server) nodeRoutes() {
	s.recoveryRoutes()
	s.route("GET /api/nodes", true, func(w http.ResponseWriter, r *http.Request) (any, error) {
		ns, e := list[Node](s.db, "node")
		if e != nil {
			return nil, e
		}
		for i := range ns {
			ns[i] = nodeStatus(ns[i])
		}
		view := r.URL.Query().Get("view")
		if view == "status" {
			type publishStatus struct {
				Failed  int `json:"failed"`
				Syncing int `json:"syncing"`
			}
			var summary publishStatus
			for _, node := range ns {
				if node.Status == "retired" {
					continue
				}
				if node.ApplyError != "" {
					summary.Failed++
				} else if node.DesiredRevision != node.AppliedRevision {
					summary.Syncing++
				}
			}
			return conditionalJSON(w, r, summary)
		}
		if view == "summary" {
			for _, node := range ns {
				if node.Metrics != nil {
					node.Metrics.Sites = nil
					node.Metrics.Hosts = nil
				}
			}
			return conditionalJSON(w, r, ns)
		}
		return ns, nil
	})
	s.conditionalRoute("GET /api/nodes/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		node, err := load[Node](s.db, "node", r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		node.Metrics = nil
		return nodeStatus(node), nil
	})
	s.conditionalRoute("GET /api/nodes/{id}/join-status", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id := r.PathValue("id")
		node, err := load[Node](s.db, "node", id)
		if err != nil {
			return nil, err
		}
		var accepted bool
		var expires int64
		err = s.db.QueryRowContext(r.Context(),
			"SELECT join_hash IS NULL AND token_hash IS NOT NULL,expires FROM auth WHERE worker=?", id).Scan(&accepted, &expires)
		if err != nil {
			return nil, err
		}
		node.Metrics = nil
		node = nodeStatus(node)
		return struct {
			Node    Node  `json:"node"`
			Online  bool  `json:"online"`
			Expires int64 `json:"expires"`
		}{node, accepted && node.Status == "online" && len(node.Capabilities) > 0, expires}, nil
	})
	s.route("POST /api/nodes", true, s.createNode)
	s.route("PUT /api/nodes/{id}", true, s.editNode)
	s.route("POST /api/nodes/{id}/rejoin", true, s.rejoinNode)
	s.route("GET /api/bootstrap/{os}/{arch}", false, s.bootstrapWorker)
	s.route("GET /api/bootstrap/linux.sh", false, s.bootstrapLinuxScript)
	s.route("GET /api/bootstrap/nginx/{package}", false, s.bootstrapNginx)
	s.route("POST "+protocol.JoinPath, false, s.join)
	s.route("POST "+protocol.RejoinPath, false, s.join)
	s.route("POST "+protocol.SyncPath, false, s.syncWorker)
	s.route("POST "+protocol.HeartbeatPath, false, s.syncWorker)
	s.route("POST "+protocol.DetachPath, false, s.ackDetach)
}
func (s *Server) createNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct{ Name, Address string }
	if e := read(r, &in); e != nil {
		return nil, e
	}
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 128 || !validateAddress(in.Address) {
		return nil, problem(400, "节点名称或地址无效，请输入主机名或 IP")
	}
	n := Node{ID: id(), Name: strings.TrimSpace(in.Name), Address: in.Address, Status: "pending"}
	token := secret(32)
	err := transaction(s.db, func(tx *sql.Tx) error {
		if e := put(tx, "node", n.ID, n); e != nil {
			return e
		}
		return setJoinToken(tx, n.ID, token)
	})
	return s.joinInfo(r, n, token), err
}
func (s *Server) editNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct{ Name, Address string }
	if e := read(r, &in); e != nil {
		return nil, e
	}
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 128 || !validateAddress(in.Address) {
		return nil, problem(400, "节点名称或地址无效")
	}
	var n Node
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		n, err = activeNode(tx, r.PathValue("id"))
		if err != nil {
			return err
		}
		n.Name = in.Name
		n.Address = in.Address
		return put(tx, "node", n.ID, n)
	})
	return nodeStatus(n), err
}
func setJoinToken(tx *sql.Tx, node, token string) error {
	_, err := tx.Exec("INSERT INTO auth(worker,join_hash,expires) VALUES(?,?,?) ON CONFLICT(worker) DO UPDATE SET join_hash=excluded.join_hash,expires=excluded.expires", node, hash(token), time.Now().Add(24*time.Hour).Unix())
	return err
}
func (s *Server) rejoinNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var n Node
	token := secret(32)
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		n, err = load[Node](tx, "node", r.PathValue("id"))
		if err != nil {
			return err
		}
		if n.DetachPending || n.RetiredAt != nil && !n.Detached {
			return problem(409, "当前机器不能重新接入")
		}
		return setJoinToken(tx, n.ID, token)
	})
	result := s.joinInfo(r, n, token)
	if n.OS != "" {
		result["linux_rejoin_command"] = "./super-ngp/worker rejoin --data-dir ./super-ngp/data --token '" + token + "'"
		result["windows_rejoin_command"] = "& .\\super-ngp\\worker.exe rejoin --data-dir .\\super-ngp\\data --token '" + token + "'"
	}
	result["rejoinOnly"] = n.Detached
	return result, err
}
func (s *Server) joinInfo(r *http.Request, n Node, token string) map[string]any {
	base := s.baseURL(r)
	return map[string]any{
		"id": n.ID, "name": n.Name, "master": base, "token": token, "expiresInHours": 24,
		"nginx_packages":                 s.availableNginxPackages(),
		"linux_command":                  makeLinuxBootstrap(base, n.ID, n.Name, token, "service"),
		"linux_quick_command":            makeLinuxQuickCommand(base, token, "service"),
		"windows_command":                makeWindowsBootstrap(base, n.ID, token, "service"),
		"linux_foreground_command":       makeLinuxBootstrap(base, n.ID, n.Name, token, "foreground"),
		"linux_foreground_quick_command": makeLinuxQuickCommand(base, token, "foreground"),
		"windows_foreground_command":     makeWindowsBootstrap(base, n.ID, token, "foreground"),
	}
}
func (s *Server) join(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in protocol.JoinRequest
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if len(in.Token) != 43 || len(in.Version) > 128 || len(in.Hostname) > 255 {
		return nil, problem(401, "无效接入凭据")
	}
	if (in.OS != "linux" && in.OS != "windows") || (in.Arch != "amd64" && in.Arch != "arm64") {
		return nil, problem(400, "Worker 平台不受支持")
	}
	var result protocol.JoinResponse
	newToken := secret(32)
	err := transaction(s.db, func(tx *sql.Tx) error {
		var node string
		if err := tx.QueryRow("SELECT worker FROM auth WHERE join_hash=? AND expires>?", hash(in.Token), time.Now().Unix()).Scan(&node); err == sql.ErrNoRows {
			return problem(401, "接入凭据无效、过期或已使用")
		} else if err != nil {
			return err
		}
		if r.URL.Path == protocol.RejoinPath && (in.ExpectedNodeID == "" || in.ExpectedReleasePublicKey == "") {
			return problem(400, "重新接入必须验证原节点 ID 和 Master 签名公钥")
		}
		if in.ExpectedNodeID != "" && in.ExpectedNodeID != node {
			return problem(409, "一次性令牌所属节点与本机身份不匹配")
		}
		pub, err := releaseKey(tx)
		if err != nil {
			return err
		}
		if in.ExpectedReleasePublicKey != "" && in.ExpectedReleasePublicKey != pub.public() {
			return problem(409, "Master 公钥与原节点登记信息不匹配")
		}
		n, err := load[Node](tx, "node", node)
		if err != nil {
			return err
		}
		if n.DetachPending || n.RetiredAt != nil && (!n.Detached || r.URL.Path != protocol.RejoinPath) {
			return problem(409, "此机器只能从原安装目录重新接入，或已彻底移除")
		}
		if n.OS == "" {
			label, e := load[string](tx, "restore-pending", node)
			if e == nil {
				if e = armRecovery(tx, &n, label); e != nil {
					return e
				}
				if e = remove(tx, "restore-pending", node); e != nil {
					return e
				}
			} else if e != sql.ErrNoRows {
				return e
			}
		}
		n.Hostname, n.OS, n.Arch, n.Version, n.LastSeen = in.Hostname, in.OS, in.Arch, in.Version, time.Now().UTC()
		if n.Detached {
			n.LastSeen = time.Time{} // Rejoining updates credentials; the next sync confirms liveness.
		} else {
			n.AppliedRevision, n.AttemptedRevision, n.ApplyError = 0, 0, ""
		}
		n.Detached, n.RetiredAt = false, nil
		n.Capabilities = nil
		n.NginxUpgrade, n.NginxReleaseID, n.NginxPreviousVersion = nil, "", ""
		if n.recovering() {
			n.Recovery.State = "waiting"
			n.Recovery.ObservedAt = nil
			n.Recovery.Error = ""
		}
		if err = put(tx, "node", node, n); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE auth SET join_hash=NULL,token_hash=?,expires=0 WHERE worker=?", hash(newToken), node); err != nil {
			return err
		}
		result = protocol.JoinResponse{NodeID: node, Token: newToken, ReleasePublicKey: pub.public()}
		return nil
	})
	if err == nil {
		s.wake(result.NodeID)
	}
	return result, err
}
func workerIdentity(db queryer, r *http.Request) (string, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 {
		return "", problem(401, "无效 Worker 凭据")
	}
	var node string
	err := db.QueryRow("SELECT worker FROM auth WHERE token_hash=?", hash(token)).Scan(&node)
	if err == sql.ErrNoRows {
		return "", problem(401, "无效 Worker 凭据")
	}
	return node, err
}
func (s *Server) channel(node string) <-chan struct{} {
	s.nodeMu.Lock()
	defer s.nodeMu.Unlock()
	if s.watch[node] == nil {
		s.watch[node] = make(chan struct{})
	}
	return s.watch[node]
}
func (s *Server) wake(nodes ...string) {
	s.nodeMu.Lock()
	defer s.nodeMu.Unlock()
	for _, node := range nodes {
		if c := s.watch[node]; c != nil {
			close(c)
			delete(s.watch, node)
		}
	}
}
func (s *Server) syncWorker(_ http.ResponseWriter, r *http.Request) (any, error) {
	node, err := workerIdentity(s.db, r)
	if err != nil {
		return nil, err
	}
	var in protocol.SyncRequest
	if err = read(r, &in); err != nil {
		return nil, err
	}
	if in.NodeID != node {
		return nil, problem(403, "节点身份不匹配")
	}
	if len(in.Version) > 128 || len(in.ApplyError) > 8192 || len(in.NginxVersion) > 512 ||
		len(in.NginxPreviousVersion) > 512 || len(in.NginxReleaseID) > 100 {
		return nil, problem(400, "回执过长")
	}
	compact := r.URL.Path == protocol.HeartbeatPath
	var failedRevision int64
	var failure string
	var fastMetricAck, needNodeInfo bool
	err = transaction(s.db, func(tx *sql.Tx) error {
		if _, e := workerIdentity(tx, r); e != nil {
			return e
		}
		n, err := load[Node](tx, "node", node)
		if err != nil {
			return err
		}
		if compact {
			if !slices.Contains(n.Capabilities, protocol.CompactHeartbeatCapability) || in.NodeInfoTag != protocol.NodeInfoTag(n.Version, n.NginxVersion, n.Capabilities) {
				needNodeInfo = true
				return nil
			}
			in.Version, in.NginxVersion, in.Capabilities = n.Version, n.NginxVersion, n.Capabilities
		} else {
			if len(in.Capabilities) > 64 {
				return problem(400, "Worker 能力字段超长")
			}
			for _, v := range in.Capabilities {
				if len(v) > 64 {
					return problem(400, "Worker 能力名称过长")
				}
			}
			if dynamicBansEnabled(n) && !slices.Contains(in.Capabilities, protocol.DynamicBanCapability) {
				if err := queueNativeBans(tx, n); err != nil {
					return err
				}
			}
			n.Version, n.NginxVersion, n.Capabilities = in.Version, in.NginxVersion, in.Capabilities
			n.NginxReleaseID, n.NginxPreviousVersion = in.NginxReleaseID, in.NginxPreviousVersion
			if task := n.NginxUpgrade; task.Active() && !slices.Contains(in.Capabilities, protocol.NginxUpgradeCapability) {
				task.Status, task.Error, task.Release = "failed", "当前接入程序已不支持 Nginx 升级，请先更新接入程序", nil
			}
		}
		n.DynamicBanTag = in.DynamicBanTag
		oldFailure, oldAttempt := n.ApplyError, n.AttemptedRevision
		if err := recordRevisionReport(tx, &n, in); err != nil {
			return err
		}
		if n.ApplyError != "" && (oldFailure != n.ApplyError || oldAttempt != n.AttemptedRevision) {
			failure, failedRevision = n.ApplyError, n.AttemptedRevision
		}
		n.LastSeen = time.Now().UTC()
		n.acceptNginxResult(in.NginxResult)
		oldUpgradeStatus, oldUpgradeError := n.UpgradeStatus, n.UpgradeError
		if u := in.Upgrade; u != nil && u.ReleaseID != "" && u.ReleaseID == n.ReleaseID {
			transfer := u.Transfer
			if !transfer.Valid() {
				transfer = nil
			}
			switch {
			case u.Status == "applied" && n.runningUpgradeTarget() && (u.Attempt == n.UpgradeAttempt || u.Attempt == ""):
				n.UpgradeStatus, n.UpgradeError, n.UpgradeTransfer = "applied", "", transfer
			case u.Attempt == n.UpgradeAttempt && (u.Status == "failed" || u.Status == "staged"):
				n.UpgradeStatus, n.UpgradeError, n.UpgradeTransfer = u.Status, u.Error, transfer
			case u.Attempt == n.UpgradeAttempt && u.Status == protocol.UpgradeDownloading &&
				(n.UpgradeStatus == "pending" || n.UpgradeStatus == protocol.UpgradeDownloading):
				n.UpgradeStatus = protocol.UpgradeDownloading
			}
		}
		n.settleWorkerUpgrade()
		if n.UpgradeStatus != oldUpgradeStatus || n.UpgradeError != oldUpgradeError {
			if err = recordUpgradeHistory(tx, n, "", n.LastSeen); err != nil {
				return err
			}
		}
		if m := in.Metrics; m != nil {
			if len(m.Sites) > 4096 || len(m.Hosts) > protocol.MaxHostMetrics || len(m.BlocklistHits) > protocol.MaxHostMetrics || len(m.AutoBanHits) > protocol.MaxAutoBanHits {
				return problem(400, "指标数量超限")
			}
			if m.Time.IsZero() {
				m.Time = n.LastSeen
			}
			policy, e := retention(tx)
			if e != nil {
				return e
			}
			cutoff := n.LastSeen.AddDate(0, 0, -policy.Days)
			// Fresh samples can age by one or two polls in the asynchronous
			// outbox. Only a backlog needs an immediate reply to drain faster.
			fastMetricAck = n.LastSeen.Sub(m.Time) > metricsCatchUpAfter
			if m.Time.Before(cutoff) || m.Time.After(n.LastSeen.Add(2*time.Minute)) {
				// Drop samples outside the time window, but acknowledge the message
				// so a persistent queue cannot starve heartbeats or config receipts.
				fastMetricAck = true
				return put(tx, "node", node, n)
			}
			if n.Metrics != nil && m.Time.After(n.Metrics.Time) {
				rate := float64(m.Requests) / m.Time.Sub(n.Metrics.Time).Seconds()
				n.RequestsPerSecond = &rate
			}
			if e := recordBlacklistHits(tx, node, m); e != nil {
				return e
			}
			m.BlocklistHits = nil // Counts have their own 24-hour retention.
			events := m.AutoBanHits
			m.AutoBanHits = nil
			if n.Metrics == nil || !m.Time.Before(n.Metrics.Time) {
				n.Metrics = m
			}
			b, e := json.Marshal(m)
			if e != nil {
				return e
			}
			insert, e := tx.Exec("INSERT OR IGNORE INTO samples(worker,time,body) VALUES(?,?,?)", node, m.Time.UnixMilli(), b)
			if e != nil {
				return e
			}
			if len(events) > 0 {
				if count, err := insert.RowsAffected(); err != nil {
					return err
				} else if count > 0 {
					if err := recordAutoBans(tx, n, events); err != nil {
						return err
					}
				}
			}
			if _, e = tx.Exec("DELETE FROM samples WHERE worker=? AND time<?", node, cutoff.UnixMilli()); e != nil {
				return e
			}
		}
		return put(tx, "node", node, n)
	})
	if err != nil {
		return nil, err
	}
	if needNodeInfo {
		return protocol.SyncResponse{NeedNodeInfo: true}, nil
	}
	if failure != "" {
		s.notice("deploy:"+node+":"+strconv.FormatInt(failedRevision, 10), "deploy_failed", "配置发布失败", node+" "+failure)
	}
	if in.Logs != nil {
		s.finishLog(node, *in.Logs)
	}
	if in.UpstreamResult != nil {
		s.finishUpstreamProbe(node, in.UpstreamResult)
	}
	advertiseCompact := !compact && slices.Contains(in.Capabilities, protocol.CompactHeartbeatCapability)
	timer := time.NewTimer(workerLongPoll)
	defer timer.Stop()
	for {
		changed := s.channel(node)
		if _, err := workerIdentity(s.db, r); err != nil {
			return nil, err
		}
		out, err := s.response(node, in)
		out.CompactHeartbeat = advertiseCompact
		if err != nil || out.Detach || out.DynamicBans != nil || out.Snapshot != nil || out.LogQuery != nil || out.UpstreamProbe != nil || out.Release != nil || out.NginxUpgrade != nil || out.CertificateJob != nil || fastMetricAck || in.ConfirmOnline || in.NginxResult != nil {
			return out, err
		}
		select {
		case <-changed:
			continue
		case <-timer.C:
			return out, nil
		case <-s.ctx.Done():
			return out, nil
		case <-r.Context().Done():
			return out, nil
		}
	}
}
func acceptRevisionReport(tx *sql.Tx, n *Node, in protocol.SyncRequest) error {
	// An older binary can deserialize new fields without implementing them.
	// Keep such a receipt out of the applied column and still deliver Worker upgrades.
	previous := map[int64]protocol.Snapshot{}
	for _, rev := range []int64{in.AppliedRevision, n.DesiredRevision} {
		if rev == 0 {
			continue
		}
		if _, ok := previous[rev]; ok {
			continue
		}
		snap, err := revision(tx, n.ID, rev)
		if err == sql.ErrNoRows {
			return problem(400, "配置版本不属于当前节点")
		}
		if err != nil {
			return err
		}
		previous[rev] = snap
	}
	if _, ok := previous[in.AttemptedRevision]; in.AttemptedRevision != 0 && !ok {
		var found int
		err := tx.QueryRow("SELECT 1 FROM revisions WHERE worker=? AND id=?", n.ID, in.AttemptedRevision).Scan(&found)
		if err == sql.ErrNoRows {
			return problem(400, "配置版本不属于当前节点")
		}
		if err != nil {
			return err
		}
	}
	n.AppliedRevision, n.AttemptedRevision, n.ApplyError = in.AppliedRevision, in.AttemptedRevision, in.ApplyError
	if in.AppliedRevision != 0 {
		if err := checkCapabilities(*n, previous[in.AppliedRevision]); err != nil {
			n.AppliedRevision = 0
			n.ApplyError = err.Error()
		}
	}
	if n.DesiredRevision != 0 && n.AppliedRevision != n.DesiredRevision {
		if err := checkCapabilities(*n, previous[n.DesiredRevision]); err != nil {
			n.AttemptedRevision = n.DesiredRevision
			n.ApplyError = "Master 暂缓下发配置：" + err.Error()
		}
	}
	return nil
}
func (s *Server) response(node string, in protocol.SyncRequest) (protocol.SyncResponse, error) {
	var out protocol.SyncResponse
	n, err := load[Node](s.db, "node", node)
	if err != nil {
		return out, err
	}
	if n.RetiredAt != nil {
		return out, problem(401, "机器已退出管理")
	}
	if n.DetachPending {
		out.Detach = true
		return out, nil
	}
	if n.recovering() {
		return s.recoveryResponse(node, in)
	}
	if n.DesiredRevision > 0 && in.AppliedRevision != n.DesiredRevision && (in.AttemptedRevision != n.DesiredRevision || in.ApplyError == "") {
		snap, err := revision(s.db, node, n.DesiredRevision)
		if err != nil {
			return out, err
		}
		// Use capabilities from this connection even if a newer Worker sync overlaps it.
		n.Capabilities = in.Capabilities
		if checkCapabilities(n, snap) == nil {
			out.Snapshot = &snap
		}
	}
	if n.ReleaseID != "" && !n.runningUpgradeTarget() &&
		(n.UpgradeStatus == "pending" || n.UpgradeStatus == "" || n.UpgradeStatus == protocol.UpgradeDownloading) {
		out.UpgradeAttempt = n.UpgradeAttempt
		if !in.Upgrade.Matches(n.ReleaseID, n.UpgradeAttempt) || in.Upgrade.Status != protocol.UpgradeDownloading {
			rel, err := load[protocol.Release](s.db, "release", n.ReleaseID)
			if err != nil {
				return out, err
			}
			out.Release = &rel
		}
	}
	if in.ActiveCertificateJob == "" && slices.Contains(in.Capabilities, protocol.HTTP01Capability) {
		out.CertificateJob, err = nextHTTPJob(s.db, node)
		if err != nil {
			return out, err
		}
	}
	if out.Snapshot == nil {
		out.DynamicBans, err = dynamicBans(s.db, n, in.DynamicBanTag)
		if err != nil {
			return out, err
		}
	}
	out.LogQuery = s.nextLog(node, in.ReadingLogPage)
	out.AutoBan, out.AutoBanTag, err = workerAutoBan(s.db, n, in.AutoBanTag)
	if err != nil {
		return out, err
	}
	if out.Snapshot == nil && out.Release == nil && slices.Contains(in.Capabilities, protocol.UpstreamProbeCapability) {
		out.UpstreamProbe = s.nextUpstreamProbe(node)
	}
	if n.NginxUpgrade.Active() && slices.Contains(in.Capabilities, protocol.NginxUpgradeCapability) &&
		out.Snapshot == nil && out.Release == nil && out.CertificateJob == nil && in.ActiveCertificateJob == "" {
		out.NginxUpgrade = n.NginxUpgrade
		if in.NginxResult != nil && in.NginxResult.Attempt == n.NginxUpgrade.Attempt {
			out.NginxUpgrade.Release = nil
			// Only the final, authenticated switch step needs the live snapshot.
			if in.NginxResult.Status == "switching" && n.AppliedRevision > 0 && strings.HasPrefix(n.NginxUpgrade.Version, "openresty") && slices.Contains(in.Capabilities, protocol.OpenRestyUpgradeCapability) {
				snap, e := revision(s.db, node, n.AppliedRevision)
				if e != nil {
					return out, e
				}
				out.NginxSnapshot = &snap
			}
		}
	}
	return out, nil
}
func revision(db queryer, node string, rev int64) (protocol.Snapshot, error) {
	var snap protocol.Snapshot
	var b []byte
	if e := db.QueryRow("SELECT body FROM revisions WHERE worker=? AND id=?", node, rev).Scan(&b); e != nil {
		return snap, e
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return snap, err
	}
	for i := range snap.Sites {
		normalizeRoutes(&snap.Sites[i])
	}
	return snap, nil
}
func saveRevision(tx *sql.Tx, n *Node, snap protocol.Snapshot) error {
	if n.DetachPending {
		return problem(409, "机器 %s 正在解除管理", n.Name)
	}
	if n.recovering() {
		return problem(409, "Worker %s 正在恢复对账，请先确认恢复配置", n.Name)
	}
	return insertRevision(tx, n, snap, 0)
}

func insertRevision(tx *sql.Tx, n *Node, snap protocol.Snapshot, floor int64) error {
	var next any // NULL uses SQLite AUTOINCREMENT for every normal publication.
	if floor > 0 {
		var above int64
		if err := tx.QueryRow("SELECT max(?,coalesce((SELECT seq FROM sqlite_sequence WHERE name='revisions'),0))+1", floor).Scan(&above); err != nil {
			return err
		}
		next = above
	}
	res, e := tx.Exec("INSERT INTO revisions(id,worker,created,body) VALUES(?,?,?,?)", next, n.ID, time.Now().Unix(), []byte("{}"))
	if e != nil {
		return e
	}
	snap.Revision, e = res.LastInsertId()
	if e != nil {
		return e
	}
	b, e := json.Marshal(snap)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE revisions SET body=? WHERE id=?", b, snap.Revision); e != nil {
		return e
	}
	n.DesiredRevision = snap.Revision
	return put(tx, "node", n.ID, n)
}
