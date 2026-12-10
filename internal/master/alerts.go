package master

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type notificationSettings struct {
	Enabled    bool   `json:"enabled"`
	BarkURL    string `json:"barkUrl"`
	WebhookURL string `json:"webhookUrl"`
}

func (settings notificationSettings) view() any {
	return map[string]any{"enabled": settings.Enabled, "barkConfigured": settings.BarkURL != "", "webhookConfigured": settings.WebhookURL != ""}
}
func settings(db queryer) (notificationSettings, error) {
	n, e := load[notificationSettings](db, "system", "notifications")
	if e == sql.ErrNoRows {
		return n, nil
	}
	return n, e
}

type alertEvent struct {
	ID              string    `json:"id"`
	Type            string    `json:"type"`
	Title           string    `json:"title"`
	Message         string    `json:"message"`
	Time            time.Time `json:"time"`
	Resource        string    `json:"resource,omitempty"`
	ResourceID      string    `json:"resourceId,omitempty"`
	IncidentID      string    `json:"incidentId,omitempty"`
	Target          string    `json:"target,omitempty"`
	Code            int       `json:"code,omitempty"`
	LatencyMS       int       `json:"latencyMs,omitempty"`
	DowntimeSeconds int64     `json:"downtimeSeconds,omitempty"`
}

type deliveryReceipt struct {
	ID            string     `json:"id"`
	EventID       string     `json:"eventId"`
	Channel       string     `json:"channel"`
	ChannelName   string     `json:"channelName,omitempty"`
	ChannelType   string     `json:"channelType,omitempty"`
	IncidentID    string     `json:"incidentId,omitempty"`
	ElapsedMS     int64      `json:"elapsedMs"`
	Time          time.Time  `json:"time"`
	OK            bool       `json:"ok"`
	Status        int        `json:"status"`
	Error         string     `json:"error,omitempty"`
	State         string     `json:"state,omitempty"`
	Attempt       int        `json:"attempt,omitempty"`
	NextAttemptAt *time.Time `json:"nextAttemptAt,omitempty"`
	CanRetry      bool       `json:"canRetry,omitempty"`
}

func (s *Server) alertRoutes() {
	s.channelRoutes()
	s.route("POST /api/notifications/test", true, s.testNotification)
	s.route("GET /api/events", true, func(http.ResponseWriter, *http.Request) (any, error) { return history(s.db, "notices") })
	s.route("GET /api/deliveries", true, s.notificationDeliveries)
	s.route("POST /api/deliveries/{id}/retry", true, s.retryNotification)
	s.route("GET /api/notifications", true, func(http.ResponseWriter, *http.Request) (any, error) { n, e := settings(s.db); return n.view(), e })
	s.route("PUT /api/notifications", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Enabled    bool
			BarkURL    *string `json:"barkUrl"`
			WebhookURL *string `json:"webhookUrl"`
		}
		if e := read(r, &in); e != nil {
			return nil, e
		}
		var n notificationSettings
		u := s.uptime
		u.mu.Lock()
		defer u.mu.Unlock()
		updated := map[string]uptimeMonitor{}
		e := transaction(s.db, func(tx *sql.Tx) error {
			var e error
			n, e = settings(tx)
			if e != nil {
				return e
			}
			if in.BarkURL != nil {
				n.BarkURL = strings.TrimSpace(*in.BarkURL)
			}
			if in.WebhookURL != nil {
				n.WebhookURL = strings.TrimSpace(*in.WebhookURL)
			}
			n.Enabled = in.Enabled
			for _, raw := range []string{n.BarkURL, n.WebhookURL} {
				if raw == "" {
					continue
				}
				u, e := url.Parse(raw)
				if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
					return problem(400, "通知地址无效")
				}
			}
			if err := syncLegacyChannels(tx, n); err != nil {
				return err
			}
			for _, kind := range []string{"bark", "webhook"} {
				if n.endpoint(kind) == "" {
					if err := u.unbindChannel(tx, kind, updated); err != nil {
						return err
					}
				}
			}
			return put(tx, "system", "notifications", n)
		})
		if e == nil {
			for id, monitor := range updated {
				u.entries[id].monitor = monitor
			}
			s.wakeNotifications()
		}
		return n.view(), e
	})
}

func (s *Server) testNotification(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		Channel string `json:"channel"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if !legacyChannelID(input.Channel) {
		return nil, problem(400, "请选择 Bark 或 Webhook")
	}
	channel, err := load[notificationChannel](s.db, notificationChannelKind, input.Channel)
	if err == sql.ErrNoRows {
		return nil, problem(409, "请先保存该通知通道的地址")
	}
	if err != nil {
		return nil, err
	}
	return s.sendTestChannel(r, channel)
}

func (s *Server) notice(key, kind, title, message string) {
	event := alertEvent{ID: id(), Type: kind, Title: title, Message: message, Time: time.Now().UTC()}
	switch parts := strings.SplitN(key, ":", 4); parts[0] {
	case "offline", "deploy", "tls", "public-tls", "expiry":
		if len(parts) > 1 {
			event.Resource, event.ResourceID = "certificate", parts[1]
			if parts[0] == "offline" || parts[0] == "deploy" {
				event.Resource = "node"
			}
		}
	case "cert":
		if len(parts) > 2 && parts[1] == "issue" {
			event.Resource, event.ResourceID = "certificate", parts[2]
		}
	}
	err := transaction(s.db, func(tx *sql.Tx) error { return queueAlertEvent(tx, event, key, nil, true) })
	if err != nil {
		log.Printf("master: record notice: %v", err)
		return
	}
	s.wakeNotifications()
}

// The event and all selected deliveries are recorded in the caller's transaction.
func queueAlertEvent(tx *sql.Tx, event alertEvent, key string, ids []string, system bool) error {
	if key != "" {
		var last int64
		err := tx.QueryRow("SELECT created FROM notices WHERE key=? ORDER BY id DESC LIMIT 1", key).Scan(&last)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if last > event.Time.Add(-24*time.Hour).Unix() {
			return nil
		}
	} else {
		key = event.ID
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO notices(key,created,body) VALUES(?,?,?)", key, event.Time.Unix(), body); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM notices WHERE id<=(SELECT id FROM notices ORDER BY id DESC LIMIT 1 OFFSET 2000)"); err != nil {
		return err
	}
	if !system && len(ids) == 0 {
		return nil
	}
	channels, err := list[notificationChannel](tx, notificationChannelKind)
	if err != nil {
		return err
	}
	for _, channel := range channels {
		if channel.Enabled && (system && channel.SystemAlerts || !system && slices.Contains(ids, channel.ID)) {
			if err := enqueueNotification(tx, event, channel, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s notificationSettings) endpoint(channel string) string {
	if channel == "bark" {
		return s.BarkURL
	}
	if channel == "webhook" {
		return s.WebhookURL
	}
	return ""
}
