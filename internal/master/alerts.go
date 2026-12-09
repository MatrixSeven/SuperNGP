package master

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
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
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Title      string    `json:"title"`
	Message    string    `json:"message"`
	Time       time.Time `json:"time"`
	Resource   string    `json:"resource,omitempty"`
	ResourceID string    `json:"resourceId,omitempty"`
}

type deliveryReceipt struct {
	ID            string     `json:"id"`
	EventID       string     `json:"eventId"`
	Channel       string     `json:"channel"`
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
			return put(tx, "system", "notifications", n)
		})
		if e == nil && n.Enabled {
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
	cfg, err := settings(s.db)
	if err != nil {
		return nil, err
	}
	var endpoint string
	switch input.Channel {
	case "bark":
		endpoint = cfg.BarkURL
	case "webhook":
		endpoint = cfg.WebhookURL
	default:
		return nil, problem(400, "请选择 Bark 或 Webhook")
	}
	if endpoint == "" {
		return nil, problem(409, "请先保存该通知通道的地址")
	}
	event := alertEvent{ID: id(), Type: "notification_test", Title: "Super NGP 测试通知", Message: "通知通道测试", Time: time.Now().UTC()}
	receipt := sendNotification(r.Context(), event, input.Channel, endpoint, id())
	receipt.Attempt = 1
	return receipt, transaction(s.db, func(tx *sql.Tx) error { return recordDelivery(tx, receipt) })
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
	err := transaction(s.db, func(tx *sql.Tx) error {
		var last int64
		e := tx.QueryRow("SELECT created FROM notices WHERE key=? ORDER BY id DESC LIMIT 1", key).Scan(&last)
		if e != nil && e != sql.ErrNoRows {
			return e
		}
		if last > event.Time.Add(-24*time.Hour).Unix() {
			return nil
		}
		b, e := json.Marshal(event)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO notices(key,created,body) VALUES(?,?,?)", key, event.Time.Unix(), b); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM notices WHERE id<=(SELECT id FROM notices ORDER BY id DESC LIMIT 1 OFFSET 2000)"); e != nil {
			return e
		}
		cfg, err := settings(tx)
		if err != nil || !cfg.Enabled {
			return err
		}
		for _, channel := range []string{"bark", "webhook"} {
			if endpoint := cfg.endpoint(channel); endpoint != "" {
				if err := enqueueNotification(tx, event, channel, endpoint, false); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("master: record notice: %v", err)
		return
	}
	s.wakeNotifications()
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

func sendNotification(ctx context.Context, event alertEvent, channel, endpoint, deliveryID string) deliveryReceipt {
	var payload any = event
	if channel == "bark" {
		payload = map[string]string{"title": event.Title, "body": event.Message, "group": "Super NGP"}
	}
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	code := 0
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", event.ID+"-"+channel)
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, e := client.Do(req)
		err = e
		if resp != nil {
			code = resp.StatusCode
			buf, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
			resp.Body.Close()
			if code < 200 || code >= 300 {
				err = fmt.Errorf("HTTP %d", code)
			} else if channel == "bark" {
				var b struct{ Code int }
				if json.Unmarshal(buf, &b) != nil || b.Code != 200 {
					err = errors.New("Bark 未确认成功")
				}
			}
		}
	}
	// HTTP client errors can contain the secret URL, so store only the public outcome.
	detail := ""
	if err != nil {
		if code > 0 {
			detail = fmt.Sprintf("接收方未确认，HTTP %d", code)
		} else {
			detail = "无法连接通知服务"
		}
	}
	state := "delivered"
	if err != nil {
		state = "failed"
	}
	return deliveryReceipt{ID: deliveryID, EventID: event.ID, Channel: channel, Time: time.Now().UTC(), OK: err == nil, Status: code, Error: detail, State: state}
}
