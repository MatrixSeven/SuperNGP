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

type Node struct {
	RetiredAt         *time.Time        `json:"retiredAt,omitempty"`
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Address           string            `json:"address"`
	Status            string            `json:"status"`
	Hostname          string            `json:"hostname"`
	OS                string            `json:"os"`
	Arch              string            `json:"arch"`
	Version           string            `json:"version"`
	Capabilities      []string          `json:"capabilities"`
	NginxVersion      string            `json:"nginxVersion"`
	DesiredRevision   int64             `json:"desiredRevision"`
	AppliedRevision   int64             `json:"appliedRevision"`
	AttemptedRevision int64             `json:"attemptedRevision"`
	ApplyError        string            `json:"applyError"`
	LastSeen          time.Time         `json:"lastSeen,omitempty"`
	ReleaseID         string            `json:"releaseId,omitempty"`
	ExpectedVersion   string            `json:"expectedVersion,omitempty"`
	UpgradeAttempt    string            `json:"upgradeAttempt,omitempty"`
	UpgradeStatus     string            `json:"upgradeStatus,omitempty"`
	UpgradeError      string            `json:"upgradeError,omitempty"`
	RequestsPerSecond *float64          `json:"requestsPerSecond"`
	Metrics           *protocol.Metrics `json:"metrics,omitempty"`
}

func nodeStatus(n Node) Node {
	if n.RetiredAt != nil {
		n.Status = "retired"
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
	s.route("GET /api/nodes", true, func(http.ResponseWriter, *http.Request) (any, error) {
		ns, e := list[Node](s.db, "node")
		for i := range ns {
			ns[i] = nodeStatus(ns[i])
		}
		return ns, e
	})
	s.route("POST /api/nodes", true, s.createNode)
	s.route("PUT /api/nodes/{id}", true, s.editNode)
	s.route("POST /api/nodes/{id}/rejoin", true, s.rejoinNode)
	s.route("GET /api/bootstrap/{os}/{arch}", false, s.bootstrapWorker)
	s.route("POST "+protocol.JoinPath, false, s.join)
	s.route("POST "+protocol.SyncPath, false, s.syncWorker)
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
		n, err = activeNode(tx, r.PathValue("id"))
		if err != nil {
			return err
		}
		return setJoinToken(tx, n.ID, token)
	})
	return s.joinInfo(r, n, token), err
}
func (s *Server) joinInfo(r *http.Request, n Node, token string) any {
	base := s.baseURL(r)
	// Single-quote parameters even when a local administrator configured the origin.
	sh := "'" + strings.ReplaceAll(base, "'", "'\"'\"'") + "'"
	ps := "'" + strings.ReplaceAll(base, "'", "''") + "'"
	insecure := ""
	if strings.HasPrefix(base, "http://") {
		insecure = " --allow-http"
	}
	linux := "(set -eu; umask 077; u=" + sh + "; t='" + token + "'; case $(uname -m) in x86_64|amd64) a=amd64;; aarch64|arm64) a=arm64;; *) exit 1;; esac; test ! -f ./super-ngp/data/identity.json || { echo 'Worker already enrolled in this directory' >&2; exit 1; }; mkdir -p ./super-ngp; f=$(mktemp ./super-ngp/worker.XXXXXX); trap 'rm -f \"$f\"' EXIT; curl -fsS --header \"Authorization: Bearer $t\" \"$u/api/bootstrap/linux/$a\" -o \"$f\"; chmod 700 \"$f\"; mv \"$f\" ./super-ngp/worker; exec ./super-ngp/worker join --data-dir ./super-ngp/data --master \"$u\" --token \"$t\"" + insecure + ")"
	psCmd := "$ErrorActionPreference='Stop'; $u=" + ps + "; $t='" + token + "'; $a=[Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant(); if ($a -eq 'x64') {$a='amd64'}; if ($a -notin @('amd64','arm64')) {throw 'Unsupported architecture'}; if (Test-Path .\\super-ngp\\data\\identity.json) {throw 'Worker already enrolled in this directory'}; New-Item -ItemType Directory -Path .\\super-ngp -Force | Out-Null; $f=Join-Path (Resolve-Path .\\super-ngp) ([guid]::NewGuid().ToString()+'.exe'); try {Invoke-WebRequest -UseBasicParsing -MaximumRedirection 0 -Headers @{Authorization=('Bearer '+$t)} -Uri ($u+'/api/bootstrap/windows/'+$a) -OutFile $f; Move-Item -Force $f .\\super-ngp\\worker.exe} finally {if (Test-Path $f) {Remove-Item $f}}; & .\\super-ngp\\worker.exe join --data-dir .\\super-ngp\\data --master $u --token $t" + insecure
	return map[string]any{"id": n.ID, "name": n.Name, "token": token, "expiresInHours": 24, "linux_command": linux, "windows_command": psCmd}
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
		n, err := load[Node](tx, "node", node)
		if err != nil {
			return err
		}
		n.Hostname, n.OS, n.Arch, n.Version, n.LastSeen = in.Hostname, in.OS, in.Arch, in.Version, time.Now().UTC()
		n.AppliedRevision, n.AttemptedRevision, n.ApplyError = 0, 0, ""
		n.Capabilities = nil
		if err = put(tx, "node", node, n); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE auth SET join_hash=NULL,token_hash=?,expires=0 WHERE worker=?", hash(newToken), node); err != nil {
			return err
		}
		pub, err := releaseKey(tx)
		if err != nil {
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
	if len(in.Version) > 128 || len(in.ApplyError) > 8192 || len(in.NginxVersion) > 512 {
		return nil, problem(400, "回执过长")
	}
	var failedRevision int64
	var failure string
	var fastMetricAck bool
	err = transaction(s.db, func(tx *sql.Tx) error {
		if _, e := workerIdentity(tx, r); e != nil {
			return e
		}
		n, err := load[Node](tx, "node", node)
		if err != nil {
			return err
		}
		oldFailure, oldAttempt := n.ApplyError, n.AttemptedRevision
		if len(in.Capabilities) > 64 {
			return problem(400, "Worker 能力字段超长")
		}
		for _, v := range in.Capabilities {
			if len(v) > 64 {
				return problem(400, "Worker 能力名称过长")
			}
		}
		n.Capabilities = in.Capabilities
		if err := acceptRevisionReport(tx, &n, in); err != nil {
			return err
		}
		if n.ApplyError != "" && (oldFailure != n.ApplyError || oldAttempt != n.AttemptedRevision) {
			failure, failedRevision = n.ApplyError, n.AttemptedRevision
		}
		n.LastSeen = time.Now().UTC()
		n.Version, n.NginxVersion = in.Version, in.NginxVersion
		if u := in.Upgrade; u != nil && u.ReleaseID != "" && u.ReleaseID == n.ReleaseID {
			switch {
			case u.Status == "applied" && n.Version == n.ExpectedVersion && (u.Attempt == n.UpgradeAttempt || u.Attempt == ""):
				n.UpgradeStatus, n.UpgradeError = "applied", ""
			case u.Attempt == n.UpgradeAttempt && (u.Status == "failed" || u.Status == "staged"):
				n.UpgradeStatus, n.UpgradeError = u.Status, u.Error
			}
		}
		if m := in.Metrics; m != nil {
			if len(m.Sites) > 4096 {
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
			fastMetricAck = n.LastSeen.Sub(m.Time) > 18*time.Second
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
			if n.Metrics == nil || !m.Time.Before(n.Metrics.Time) {
				n.Metrics = m
			}
			b, e := json.Marshal(m)
			if e != nil {
				return e
			}
			if _, e = tx.Exec("INSERT OR IGNORE INTO samples(worker,time,body) VALUES(?,?,?)", node, m.Time.UnixMilli(), b); e != nil {
				return e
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
	if failure != "" {
		s.notice("deploy:"+node+":"+strconv.FormatInt(failedRevision, 10), "deploy_failed", "配置发布失败", node+" "+failure)
	}
	if in.Logs != nil {
		s.finishLog(node, *in.Logs)
	}
	timer := time.NewTimer(18 * time.Second)
	defer timer.Stop()
	for {
		changed := s.channel(node)
		if _, err := workerIdentity(s.db, r); err != nil {
			return nil, err
		}
		out, err := s.response(node, in)
		if err != nil || out.Snapshot != nil || out.LogQuery != nil || out.Release != nil || out.CertificateJob != nil || fastMetricAck {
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
	if n.DesiredRevision != 0 {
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
	if n.ReleaseID != "" && n.ExpectedVersion != n.Version && (n.UpgradeStatus == "pending" || n.UpgradeStatus == "") {
		rel, err := load[protocol.Release](s.db, "release", n.ReleaseID)
		if err != nil {
			return out, err
		}
		out.Release = &rel
		out.UpgradeAttempt = n.UpgradeAttempt
	}
	if in.ActiveCertificateJob == "" && slices.Contains(in.Capabilities, protocol.HTTP01Capability) {
		out.CertificateJob, err = nextHTTPJob(s.db, node)
		if err != nil {
			return out, err
		}
	}
	out.LogQuery = s.nextLog(node)
	return out, nil
}
func revision(db queryer, node string, rev int64) (protocol.Snapshot, error) {
	var snap protocol.Snapshot
	var b []byte
	if e := db.QueryRow("SELECT body FROM revisions WHERE worker=? AND id=?", node, rev).Scan(&b); e != nil {
		return snap, e
	}
	return snap, json.Unmarshal(b, &snap)
}
func saveRevision(tx *sql.Tx, n *Node, snap protocol.Snapshot) error {
	res, e := tx.Exec("INSERT INTO revisions(worker,created,body) VALUES(?,?,?)", n.ID, time.Now().Unix(), []byte("{}"))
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
