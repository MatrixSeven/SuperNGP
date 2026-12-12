package master

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"super-ngp/internal/protocol"
)

// Reports received in a restored namespace belong to a different history,
// even when the integer happens to exist for this very Worker in SQLite.
const maxRecoveryFloor int64 = 1 << 52

type nodeRecovery struct {
	BackupServices []string `json:"backupServices"`
	Dispatched     bool     `json:"dispatched,omitempty"`

	RestoreID         string     `json:"restoreId"`
	State             string     `json:"state"`
	ReportedApplied   int64      `json:"reportedApplied"`
	ReportedAttempted int64      `json:"reportedAttempted"`
	HighWater         int64      `json:"highWater"`
	BackupDesired     int64      `json:"backupDesired"`
	Revision          int64      `json:"revision"`
	DurableWatermark  bool       `json:"durableWatermark"`
	ObservedAt        *time.Time `json:"observedAt,omitempty"`
	Error             string     `json:"error,omitempty"`
}

func (n Node) recoveryRevoked() bool { return n.Recovery != nil && n.Recovery.State == "revoked" }

func (n Node) recovering() bool { return n.Recovery != nil && n.Recovery.State != "complete" }

func (s *Server) beginRestore(label string) error {
	if label == "" {
		return nil
	}
	if !versionPattern.MatchString(label) {
		return errors.New("restore-id must be 1–100 letters, digits, dots, underscores, hyphens or plus signs")
	}
	return transaction(s.db, func(tx *sql.Tx) error {
		_, e := load[bool](tx, "restore-run", label)
		if e == nil {
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		nodes, e := list[Node](tx, "node")
		if e != nil {
			return e
		}
		for _, n := range nodes {
			if n.RetiredAt != nil {
				continue
			}
			if n.OS == "" {
				// A node recorded as pending may have joined and gone live after the backup.
				if e = put(tx, "restore-pending", n.ID, label); e != nil {
					return e
				}
				continue
			}
			if e = armRecovery(tx, &n, label); e != nil {
				return e
			}
			if e = put(tx, "node", n.ID, n); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("DELETE FROM objects WHERE kind=? AND json_extract(body,'$.usedAt') IS NULL", consoleInviteKind); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM sessions"); e != nil {
			return e
		}
		if _, e = tx.Exec("UPDATE auth SET join_hash=NULL,expires=0"); e != nil {
			return e
		}
		return put(tx, "restore-run", label, true)
	})
}

func armRecovery(db queryer, n *Node, label string) error {
	floor := max(n.AppliedRevision, n.AttemptedRevision, n.DesiredRevision)
	if n.Recovery != nil {
		floor = max(floor, n.Recovery.HighWater, n.Recovery.Revision)
	}
	r := &nodeRecovery{RestoreID: label, State: "waiting", BackupDesired: n.DesiredRevision, HighWater: floor, BackupServices: []string{}}
	if n.DesiredRevision > 0 {
		snap, e := revision(db, n.ID, n.DesiredRevision)
		if e != nil {
			return e
		}
		for _, site := range snap.Sites {
			r.BackupServices = append(r.BackupServices, site.Name)
		}
	}
	n.Recovery = r
	n.AppliedRevision, n.AttemptedRevision, n.ApplyError = 0, 0, ""
	n.LastSeen = time.Time{}
	if n.ReleaseID != "" && (n.UpgradeStatus == "pending" || n.UpgradeStatus == "staged" || n.UpgradeStatus == "" || n.UpgradeStatus == protocol.UpgradeDownloading) {
		n.UpgradeStatus, n.UpgradeError = "failed", "已取消备份中未确认的升级任务，请核对运行版本后重新指定"
		n.UpgradeAttempt = ""
		n.UpgradeTransfer = nil
	}
	return nil
}

func recordRevisionReport(tx *sql.Tx, n *Node, in protocol.SyncRequest) error {
	if !n.recovering() {
		if in.RevisionHighWater < 0 {
			return problem(400, "Worker 修订水位无效")
		}
		if in.RevisionHighWater > n.DesiredRevision {
			return problem(409, "Worker 的本地修订水位高于 Master 目标，请确认是否需要从备份恢复对账")
		}
		return acceptRevisionReport(tx, n, in)
	}
	r := n.Recovery
	// Keep the global SQLite AUTOINCREMENT namespace and browser integer math safe.
	if in.AppliedRevision < 0 || in.AttemptedRevision < 0 || in.RevisionHighWater < 0 || max(in.AppliedRevision, in.AttemptedRevision, in.RevisionHighWater) > max(maxRecoveryFloor, r.Revision, r.HighWater) {
		return problem(400, "Worker 修订号超出恢复范围")
	}
	observed := time.Now().UTC()
	r.ObservedAt = &observed
	r.ReportedApplied, r.ReportedAttempted = in.AppliedRevision, in.AttemptedRevision
	r.DurableWatermark = slices.Contains(in.Capabilities, "revision-high-water")
	water := max(in.AppliedRevision, in.AttemptedRevision, in.RevisionHighWater)
	if r.State == "reconciling" && water <= r.Revision && (r.Dispatched || water < r.Revision) {
		if in.AppliedRevision == r.Revision && in.ApplyError == "" {
			snap, e := revision(tx, n.ID, r.Revision)
			if e != nil {
				return e
			}
			if e = checkCapabilities(*n, snap); e != nil {
				r.Error = e.Error()
				return nil
			}
			n.AppliedRevision, n.AttemptedRevision, n.ApplyError = r.Revision, 0, ""
			if in.AttemptedRevision == r.Revision {
				n.AttemptedRevision = r.Revision
			}
			r.State, r.Error = "complete", ""
		} else if in.AttemptedRevision == r.Revision && in.ApplyError != "" {
			n.AttemptedRevision, n.ApplyError = r.Revision, in.ApplyError
			r.Error = in.ApplyError
		}
		return nil
	}
	r.HighWater = max(r.HighWater, water, r.Revision)
	r.State = "observed"
	r.Error = in.ApplyError
	return nil
}

func (s *Server) recoveryRoutes() {
	s.route("POST /api/nodes/{id}/recover", true, s.recoverNode)
	s.route("POST /api/nodes/{id}/recover/revoke", true, s.revokeRecovery)
	s.route("POST /api/nodes/{id}/reapply", true, s.reapplyNode)
}

func (s *Server) revokeRecovery(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, e := activeNode(tx, id)
		if e != nil {
			return e
		}
		if !n.recovering() {
			return problem(409, "节点没有待处理的恢复")
		}
		if _, e = tx.Exec("UPDATE auth SET join_hash=NULL,token_hash=NULL,expires=0 WHERE worker=?", id); e != nil {
			return e
		}
		n.Recovery.State = "revoked"
		n.Recovery.ObservedAt = nil
		return put(tx, "node", id, n)
	})
	if err == nil {
		s.wake(id)
	}
	return ok(), err
}

func (s *Server) recoverNode(_ http.ResponseWriter, req *http.Request) (any, error) {
	var in struct {
		RestoreID   string `json:"restoreId"`
		HighWater   int64  `json:"highWater"`
		AllowEmpty  bool   `json:"allowEmpty"`
		AllowLegacy bool   `json:"allowLegacy"`
		LegacyFloor *int64 `json:"legacyHighWater"`
	}
	if e := read(req, &in); e != nil {
		return nil, e
	}
	id := req.PathValue("id")
	var n Node
	e := transaction(s.db, func(tx *sql.Tx) error {
		var e error
		n, e = activeNode(tx, id)
		if e != nil {
			return e
		}
		if !n.recovering() || n.Recovery.RestoreID != in.RestoreID {
			return problem(409, "节点没有该备份的待处理恢复")
		}
		r := n.Recovery
		if r.State != "observed" && !(r.State == "reconciling" && r.Error != "") {
			return problem(409, "请先等待 Worker 回报，或查看正在执行的恢复版本")
		}
		if r.HighWater != in.HighWater || r.ObservedAt == nil || time.Since(*r.ObservedAt) > 90*time.Second {
			return problem(409, "节点回报已变化或过期，请刷新并等待最新心跳")
		}
		floor := max(r.HighWater, r.Revision)
		if !r.DurableWatermark {
			if !in.AllowLegacy || in.LegacyFloor == nil || *in.LegacyFloor < floor || *in.LegacyFloor > max(maxRecoveryFloor, floor) {
				return problem(409, "旧 Worker 未报告持久化修订水位，请核对并输入该机器见过的最高修订号")
			}
			floor = *in.LegacyFloor
		}
		var snap protocol.Snapshot
		if r.BackupDesired > 0 {
			snap, e = revision(tx, id, r.BackupDesired)
			if e != nil {
				return e
			}
		} else if snap.LogPolicy, e = logPolicy(tx); e != nil {
			return e
		}
		if len(snap.Sites) == 0 && !in.AllowEmpty {
			return problem(409, "备份目标未包含站点，须明确确认空配置")
		}
		// Unreconciled nodes were excluded from certificate rotation.
		if e = refreshSnapshotCertificates(tx, &snap); e != nil {
			return e
		}
		if e = checkExistingSites(tx, snap); e != nil {
			return e
		}
		if e = checkCapabilities(n, snap); e != nil {
			return e
		}
		if _, e = validateRendered(snap); e != nil {
			return e
		}
		// Explicitly advance the global sequence only on this authenticated admin
		// decision. Other Workers stay isolated until they report their own floor.
		if e = insertRevision(tx, &n, snap, floor); e != nil {
			return e
		}
		r.State, r.Error, r.Revision, r.Dispatched = "reconciling", "", n.DesiredRevision, false
		n.AttemptedRevision, n.ApplyError = 0, ""
		return put(tx, "node", id, n)
	})
	if e == nil {
		s.wake(id)
	}
	return nodeStatus(n), e
}

// Mark delivery before releasing the new snapshot. A report matching its number
// before any delivery belongs to the other history and needs a fresh approval.
func (s *Server) recoveryResponse(node string, in protocol.SyncRequest) (protocol.SyncResponse, error) {
	var out protocol.SyncResponse
	e := transaction(s.db, func(tx *sql.Tx) error {
		n, e := load[Node](tx, "node", node)
		if e != nil {
			return e
		}
		r := n.Recovery
		if r == nil || r.State != "reconciling" || in.AppliedRevision == r.Revision || (in.AttemptedRevision == r.Revision && in.ApplyError != "") {
			return nil
		}
		snap, e := revision(tx, node, r.Revision)
		if e != nil {
			return e
		}
		peer := n
		peer.Capabilities = in.Capabilities
		if e = checkCapabilities(peer, snap); e != nil {
			return nil
		}
		if _, e = snapshotCertificates(snap); e != nil {
			r.Error = e.Error()
			return put(tx, "node", node, n)
		}
		if !r.Dispatched {
			r.Dispatched = true
			if e = put(tx, "node", node, n); e != nil {
				return e
			}
		}
		out.Snapshot = &snap
		return nil
	})
	return out, e
}
