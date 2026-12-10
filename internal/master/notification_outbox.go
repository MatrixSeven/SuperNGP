package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"sort"
	"time"
)

const pendingAlertLimit = 2000

var deliveryBackoff = []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute, 20 * time.Minute}

type notificationJob struct {
	Event      alertEvent      `json:"event"`
	TargetHash string          `json:"targetHash"`
	Created    time.Time       `json:"created"`
	Receipt    deliveryReceipt `json:"receipt"`
}

func recordDelivery(tx *sql.Tx, receipt deliveryReceipt) error {
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO deliveries(created,body) VALUES(?,?)", receipt.Time.Unix(), body); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM deliveries WHERE id <= (SELECT id FROM deliveries ORDER BY id DESC LIMIT 1 OFFSET 2000)")
	return err
}

func enqueueNotification(tx *sql.Tx, event alertEvent, channel notificationChannel, manual bool) error {
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM notification_outbox").Scan(&count); err != nil {
		return err
	}
	now := time.Now().UTC()
	receipt := notificationReceipt(event, channel, id())
	receipt.State, receipt.NextAttemptAt = "pending", &now
	if count >= pendingAlertLimit {
		if manual {
			return problem(409, "告警投递队列已满，请等待处理")
		}
		receipt.State, receipt.Error, receipt.NextAttemptAt = "failed", "告警投递队列已满", nil
		receipt.CanRetry = true
		return recordDelivery(tx, receipt)
	}
	job := notificationJob{Event: event, TargetHash: channelTargetHash(channel), Created: now, Receipt: receipt}
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO notification_outbox(id,event_id,channel,created,next_at,body) VALUES(?,?,?,?,?,?)", receipt.ID, event.ID, channel.ID, now.Unix(), now.UnixMilli(), body)
	return err
}

func (s *Server) wakeNotifications() {
	select {
	case s.deliveryWake <- struct{}{}:
	default:
	}
}

func (s *Server) startNotificationOutbox() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		s.wakeNotifications()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			case <-s.deliveryWake:
			}
			// One dispatcher owns the oldest due jobs. Bound concurrent requests
			// during bursts and avoid requiring a network call in an API handler.
			for range 8 {
				if s.ctx.Err() != nil {
					return
				}
				worked, err := s.processNotification(time.Now().UTC())
				if err != nil {
					log.Printf("master: notification outbox: %v", err)
					break
				}
				if !worked {
					break
				}
			}
		}
	}()
}

func (s *Server) processNotification(now time.Time) (bool, error) {
	var body []byte
	if err := s.db.QueryRow("SELECT body FROM notification_outbox WHERE next_at<=? ORDER BY next_at,id LIMIT 1", now.UnixMilli()).Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	var job notificationJob
	if err := json.Unmarshal(body, &job); err != nil {
		return false, err
	}
	channel, err := load[notificationChannel](s.db, notificationChannelKind, job.Receipt.Channel)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	switch {
	case now.Sub(job.Created) >= 24*time.Hour:
		job.Receipt.State, job.Receipt.Error = "cancelled", "投递已超过保留时限"
	case errors.Is(err, sql.ErrNoRows) || channelTargetHash(channel) != job.TargetHash:
		job.Receipt.State, job.Receipt.Error = "cancelled", "渠道已删除或配置已变更，可核对后重试"
	case !channel.Enabled:
		job.Receipt.State, job.Receipt.Error = "cancelled", "通知渠道已停用，可启用后重试"
	default:
		r := sendNotification(s.ctx, job.Event, channel, job.Receipt.ID)
		if s.ctx.Err() != nil {
			// On shutdown retain the original queue entry and idempotency key.
			return false, nil
		}
		r.Attempt = job.Receipt.Attempt + 1
		if !r.OK && r.Attempt <= len(deliveryBackoff) && retryableNotification(r.Status) {
			next := r.Time.Add(deliveryBackoff[r.Attempt-1])
			r.State, r.NextAttemptAt = "retrying", &next
			job.Receipt = r
			b, err := json.Marshal(job)
			if err != nil {
				return false, err
			}
			_, err = s.db.Exec("UPDATE notification_outbox SET body=?,next_at=? WHERE id=?", b, next.UnixMilli(), r.ID)
			return true, err
		}
		job.Receipt = r
	}
	job.Receipt.Time, job.Receipt.NextAttemptAt = time.Now().UTC(), nil
	job.Receipt.CanRetry = !job.Receipt.OK
	return true, transaction(s.db, func(tx *sql.Tx) error {
		if err := recordDelivery(tx, job.Receipt); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM notification_outbox WHERE id=?", job.Receipt.ID)
		return err
	})
}

func retryableNotification(status int) bool {
	return status == 0 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func (s *Server) notificationDeliveries(_ http.ResponseWriter, r *http.Request) (any, error) {
	query := r.URL.Query()
	channel, state, incident := query.Get("channel"), query.Get("state"), query.Get("incident")
	limit := 200
	if state != "" {
		limit = 2000
	}
	// Filter by destination and incident before limiting history so a busy
	// channel cannot hide deliveries belonging to a different incident.
	rows, err := s.db.Query(`SELECT body FROM deliveries WHERE (?='' OR json_extract(body,'$.channel')=?)
		AND (?='' OR json_extract(body,'$.incidentId')=?) ORDER BY id DESC LIMIT ?`, channel, channel, incident, incident, limit)
	if err != nil {
		return nil, err
	}
	items := []deliveryReceipt{}
	for rows.Next() {
		var row deliveryReceipt
		var body []byte
		if err := rows.Scan(&body); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(body, &row); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT body FROM notification_outbox WHERE (?='' OR channel=?)
		AND (?='' OR json_extract(body,'$.receipt.incidentId')=?) ORDER BY created DESC,id LIMIT ?`,
		channel, channel, incident, incident, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var job notificationJob
		if err := json.Unmarshal(body, &job); err != nil {
			return nil, err
		}
		items = append(items, job.Receipt)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Time.After(items[j].Time) })
	newer := make(map[string]bool)
	for i := range items {
		key := items[i].EventID + "/" + items[i].Channel
		if newer[key] {
			items[i].CanRetry = false
		}
		newer[key] = true
	}
	if state != "" {
		items = slices.DeleteFunc(items, func(item deliveryReceipt) bool { return item.State != state })
	}
	return items[:min(len(items), 200)], rows.Err()
}

func (s *Server) retryNotification(_ http.ResponseWriter, r *http.Request) (any, error) {
	err := transaction(s.db, func(tx *sql.Tx) error {
		var body []byte
		if err := tx.QueryRow("SELECT body FROM deliveries WHERE json_extract(body,'$.id')=?", r.PathValue("id")).Scan(&body); err != nil {
			return err
		}
		var past deliveryReceipt
		if err := json.Unmarshal(body, &past); err != nil {
			return err
		}
		if past.OK {
			return problem(409, "已送达的通知无需重试")
		}
		if err := tx.QueryRow("SELECT body FROM notices WHERE json_extract(body,'$.id')=?", past.EventID).Scan(&body); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return problem(409, "关联事件已清理或此次为测试投递")
			}
			return err
		}
		var event alertEvent
		if err := json.Unmarshal(body, &event); err != nil {
			return err
		}
		var existing int
		err := tx.QueryRow(`SELECT 1 FROM notification_outbox WHERE event_id=? AND channel=?
			UNION ALL SELECT 1 FROM deliveries WHERE json_extract(body,'$.eventId')=? AND json_extract(body,'$.channel')=? AND json_extract(body,'$.ok')=1 LIMIT 1`,
			event.ID, past.Channel, event.ID, past.Channel).Scan(&existing)
		if err == nil {
			return problem(409, "此事件已送达或正在排队")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		channel, err := load[notificationChannel](tx, notificationChannelKind, past.Channel)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !channel.Enabled {
			return problem(409, "请先启用并配置该渠道")
		}
		if err != nil {
			return err
		}
		return enqueueNotification(tx, event, channel, true)
	})
	if err == nil {
		s.wakeNotifications()
	}
	return ok(), err
}
