package master

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"super-ngp/internal/protocol"
)

func (s *Server) detachNode(_ http.ResponseWriter, r *http.Request) (any, error) {
	var n Node
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		n, err = load[Node](tx, "node", r.PathValue("id"))
		if err != nil || n.DetachPending || n.Detached {
			return err
		}
		if n.RetiredAt != nil || n.recovering() || !slices.Contains(n.Capabilities, protocol.DetachCapability) {
			return problem(409, "机器需要接入支持解除管理的程序版本，并完成恢复对账")
		}
		if err = guardMigration(tx, n.ID); err != nil {
			return err
		}
		if jobs, err := activeNodeCertificateJobs(tx, n.ID); err != nil {
			return err
		} else if len(jobs) > 0 {
			return problem(409, "请等待 HTTP-01 签发任务完成")
		}
		// Keep the node credential until the agent has recorded the pending detach locally.
		if _, err := tx.Exec("UPDATE auth SET join_hash=NULL,expires=0 WHERE worker=?", n.ID); err != nil {
			return err
		}
		n.DetachPending = true
		requestedAt := time.Now().UTC()
		n.DetachRequestedAt = &requestedAt
		return put(tx, "node", n.ID, n)
	})
	if err == nil {
		s.wake(n.ID)
	}
	return nodeStatus(n), err
}

func (s *Server) ackDetach(_ http.ResponseWriter, r *http.Request) (any, error) {
	var node string
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		node, err = workerIdentity(tx, r)
		if err != nil {
			return err
		}
		n, err := load[Node](tx, "node", node)
		if err != nil {
			return err
		}
		if !n.DetachPending {
			return problem(409, "机器没有待执行的解除管理任务")
		}
		if _, err := tx.Exec("DELETE FROM auth WHERE worker=?", node); err != nil {
			return err
		}
		at := time.Now().UTC()
		n.DetachPending, n.Detached, n.RetiredAt, n.Status = false, true, &at, "retired"
		return put(tx, "node", n.ID, n)
	})
	if err == nil {
		s.wake(node)
	}
	return map[string]bool{"detached": err == nil}, err
}
