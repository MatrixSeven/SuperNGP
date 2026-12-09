package master

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

const upgradeHistoryKind = "node-upgrade-history"
const upgradeHistoryLimit = 20

type upgradeHistoryEntry struct {
	Attempt   string     `json:"attempt"`
	From      string     `json:"from,omitempty"`
	Target    string     `json:"target"`
	Status    string     `json:"status"`
	Error     string     `json:"error,omitempty"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

func upgradeHistory(db queryer, nodeID string) ([]upgradeHistoryEntry, error) {
	rows, err := load[[]upgradeHistoryEntry](db, upgradeHistoryKind, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return []upgradeHistoryEntry{}, nil
	}
	return rows, err
}

func upgradeHistoryCurrent(node Node) upgradeHistoryEntry {
	attempt := node.UpgradeAttempt
	if attempt == "" {
		attempt = node.ReleaseID
	}
	detail := []rune(node.UpgradeError)
	if len(detail) > 2048 {
		detail = detail[:2048]
	}
	return upgradeHistoryEntry{
		Attempt: attempt, Target: node.ExpectedVersion, Status: node.UpgradeStatus, Error: string(detail),
		StartedAt: node.UpgradeStartedAt, UpdatedAt: node.LastSeen,
	}
}

func recordUpgradeHistory(tx *sql.Tx, node Node, previousVersion string, at time.Time) error {
	row := upgradeHistoryCurrent(node)
	if row.Attempt == "" || row.Target == "" {
		return nil
	}
	row.From, row.UpdatedAt = previousVersion, at
	history, err := upgradeHistory(tx, node.ID)
	if err != nil {
		return err
	}
	if len(history) > 0 && history[0].Attempt == row.Attempt {
		if history[0].Status == row.Status && history[0].Error == row.Error {
			return nil
		}
		row.From = history[0].From
		history[0] = row
	} else {
		history = append([]upgradeHistoryEntry{row}, history...)
		history = history[:min(len(history), upgradeHistoryLimit)]
	}
	return put(tx, upgradeHistoryKind, node.ID, history)
}

func (s *Server) nodeUpgradeHistory(_ http.ResponseWriter, r *http.Request) (any, error) {
	node, err := load[Node](s.db, "node", r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	history, err := upgradeHistory(s.db, node.ID)
	if err != nil {
		return nil, err
	}
	current := upgradeHistoryCurrent(nodeStatus(node))
	if current.Attempt != "" && current.Target != "" && (len(history) == 0 || history[0].Attempt != current.Attempt) {
		history = append([]upgradeHistoryEntry{current}, history...)
	}
	return history, nil
}
