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
	ID      string    `json:"id"`
	Type    string    `json:"type"`
	Title   string    `json:"title"`
	Message string    `json:"message"`
	Time    time.Time `json:"time"`
}

func (s *Server) alertRoutes() {
	s.route("GET /api/events", true, func(http.ResponseWriter, *http.Request) (any, error) { return history(s.db, "notices") })
	s.route("GET /api/deliveries", true, func(http.ResponseWriter, *http.Request) (any, error) { return history(s.db, "deliveries") })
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
		return n.view(), e
	})
}
func (s *Server) notice(key, kind, title, message string) {
	event := alertEvent{ID: id(), Type: kind, Title: title, Message: message, Time: time.Now().UTC()}
	created := false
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
		created = true
		return nil
	})
	if err != nil {
		log.Printf("master: record notice: %v", err)
		return
	}
	if !created {
		return
	}
	n, err := settings(s.db)
	if err != nil || !n.Enabled {
		return
	}
	// Avoid retaining worker sync connections while the configured webhook responds.
	for _, target := range []struct{ channel, url string }{{"bark", n.BarkURL}, {"webhook", n.WebhookURL}} {
		if target.url == "" {
			continue
		}
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.deliver(event, target.channel, target.url) }()
	}
}
func (s *Server) deliver(event alertEvent, channel, endpoint string) {
	var payload any = event
	if channel == "bark" {
		payload = map[string]string{"title": event.Title, "body": event.Message, "group": "Super NGP"}
	}
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	code := 0
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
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
	now := time.Now().UTC()
	out, _ := json.Marshal(map[string]any{"id": id(), "eventId": event.ID, "channel": channel, "time": now, "ok": err == nil, "status": code, "error": detail})
	if err := transaction(s.db, func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO deliveries(created,body) VALUES(?,?)", now.Unix(), out); e != nil {
			return e
		}
		_, e := tx.Exec("DELETE FROM deliveries WHERE id<=(SELECT id FROM deliveries ORDER BY id DESC LIMIT 1 OFFSET 2000)")
		return e
	}); err != nil {
		log.Printf("master: record notification delivery: %v", err)
	}
}
