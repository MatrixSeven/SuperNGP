package master

import (
	"database/sql"
	"errors"
)

func obsoleteUptimeNotice(tx *sql.Tx, event alertEvent) (string, error) {
	if event.Resource != "monitor" {
		return "", nil
	}
	monitor, err := load[uptimeMonitor](tx, uptimeKind, event.ResourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "监控已移除", nil
	}
	if err != nil {
		return "", err
	}
	if monitor.Paused {
		return "监控已暂停", nil
	}
	var latest string
	err = tx.QueryRow(`SELECT id FROM uptime_incidents WHERE monitor_id=? ORDER BY started_at DESC,rowid DESC LIMIT 1`, monitor.ID).Scan(&latest)
	if errors.Is(err, sql.ErrNoRows) || err == nil && latest != event.IncidentID {
		return "监控目标或关联事件已变化", nil
	}
	if err != nil {
		return "", err
	}
	if event.Type == "uptime_recovered" {
		if monitor.IncidentID != "" {
			return "已发生新的故障", nil
		}
	} else if event.IncidentID == "" || monitor.IncidentID != event.IncidentID || monitor.Status != "down" {
		return "关联故障已结束", nil
	}
	return "", nil
}

func cancelUptimeNotices(tx *sql.Tx, monitor, incident, reason string) error {
	pending, err := queryJSON[notificationJob](tx, `SELECT body FROM notification_outbox WHERE json_extract(body,'$.event.resource')='monitor'
 AND json_extract(body,'$.event.resourceId')=? AND (?='' OR json_extract(body,'$.event.incidentId')=?)`, monitor, incident, incident)
	if err != nil {
		return err
	}
	for _, job := range pending {
		r := job.Receipt
		if r.State == "sending" {
			if _, err := tx.Exec(`UPDATE notification_outbox SET body=json_set(body,'$.cancelReason',?) WHERE id=?`, reason, r.ID); err != nil {
				return err
			}
			continue
		}
		r.State, r.Error, r.CanRetry = "cancelled", reason, false
		if err := finishDelivery(tx, r); err != nil {
			return err
		}
	}
	// Also disable the manual retry on older failure receipts for this incident.
	_, err = tx.Exec(`UPDATE deliveries SET body=json_set(body,'$.canRetry',json('false'))
 WHERE json_extract(body,'$.canRetry')=1 AND json_extract(body,'$.incidentId') IN
 (SELECT id FROM uptime_incidents WHERE monitor_id=? AND (?='' OR id=?))`, monitor, incident, incident)
	return err
}
