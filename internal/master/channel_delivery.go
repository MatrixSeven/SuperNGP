package master

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) sendTestChannel(r *http.Request, channel notificationChannel) (any, error) {
	event := alertEvent{ID: id(), Type: "notification_test", Title: "Super NGP 测试通知", Message: "通知渠道测试", Time: time.Now().UTC()}
	receipt := sendNotification(r.Context(), event, channel, id())
	receipt.Attempt = 1
	return receipt, transaction(s.db, func(tx *sql.Tx) error { return recordDelivery(tx, receipt) })
}

func notificationReceipt(event alertEvent, channel notificationChannel, deliveryID string) deliveryReceipt {
	return deliveryReceipt{ID: deliveryID, EventID: event.ID, Channel: channel.ID, ChannelName: channel.Name,
		ChannelType: channel.Type, IncidentID: event.IncidentID, Time: time.Now().UTC()}
}

func channelTargetHash(channel notificationChannel) string {
	// Keep the legacy URL digest compatible with pending deliveries made by older Masters.
	if legacyChannelID(channel.ID) {
		return hash(channel.Config["url"])
	}
	config, _ := json.Marshal(channel.Config)
	return hash(channel.Type + ":" + string(config))
}

func signNotification(secret string, body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return mac.Sum(nil)
}

func channelNotification(event alertEvent, channel notificationChannel, now time.Time) (string, map[string]string, any) {
	config := channel.Config
	endpoint := config["url"]
	headers := map[string]string{}
	var payload any = event
	text := "**" + event.Title + "**\n" + event.Message
	down := event.Type == "uptime_down" || event.Type == "uptime_reminder"
	switch channel.Type {
	case "bark":
		group, level := config["group"], config["level"]
		if group == "" {
			group = "Super NGP"
		}
		if level == "" && down {
			level = "timeSensitive"
		}
		bark := map[string]string{"title": event.Title, "body": event.Message, "group": group}
		if level != "" {
			bark["level"] = level
		}
		if config["sound"] != "" {
			bark["sound"] = config["sound"]
		}
		payload = bark
	case "feishu":
		color := "green"
		if down {
			color = "red"
		}
		card := map[string]any{"msg_type": "interactive", "card": map[string]any{
			"schema": "2.0",
			"header": map[string]any{"template": color, "title": map[string]string{"tag": "plain_text", "content": event.Title}},
			"body":   map[string]any{"elements": []map[string]string{{"tag": "markdown", "content": event.Message}}},
		}}
		if secret := config["secret"]; secret != "" {
			stamp := strconv.FormatInt(now.Unix(), 10)
			card["timestamp"] = stamp
			card["sign"] = base64.StdEncoding.EncodeToString(signNotification(stamp+"\n"+secret, nil))
		}
		payload = card
	case "wecom":
		color := "info"
		if down {
			color = "warning"
		}
		content := "<font color=\"" + color + "\">" + event.Title + "</font>\n" + event.Message
		payload = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": content}}
	case "dingtalk":
		payload = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": event.Title, "text": text}}
		if secret := config["secret"]; secret != "" {
			u, _ := uptimeURL(endpoint)
			stamp := strconv.FormatInt(now.UnixMilli(), 10)
			sig := base64.StdEncoding.EncodeToString(signNotification(secret, []byte(stamp+"\n"+secret)))
			query := u.Query()
			query.Set("timestamp", stamp)
			query.Set("sign", sig)
			u.RawQuery = query.Encode()
			endpoint = u.String()
		}
	case "telegram":
		base := config["baseUrl"]
		if base == "" {
			base = "https://api.telegram.org"
		}
		endpoint = strings.TrimRight(base, "/") + "/bot" + config["token"] + "/sendMessage"
		payload = map[string]string{"chat_id": config["chatId"], "parse_mode": "HTML",
			"text": "<b>" + html.EscapeString(event.Title) + "</b>\n" + html.EscapeString(event.Message)}
	case "webhook":
		_ = json.Unmarshal([]byte(config["headers"]), &headers)
	}
	return endpoint, headers, payload
}

func sendNotification(ctx context.Context, event alertEvent, channel notificationChannel, deliveryID string) deliveryReceipt {
	begin := time.Now()
	result := notificationReceipt(event, channel, deliveryID)
	result.State = "failed"
	if result.Channel == "" {
		result.Channel = "test:" + channel.Type
	}
	endpoint, headers, payload := channelNotification(event, channel, begin)
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	result.Error = "无法连接通知服务"
	if err == nil {
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", event.ID+"-"+result.Channel)
		if secret := channel.Config["secret"]; secret != "" && channel.Type == "webhook" {
			req.Header.Set("X-Super-NGP-Signature", "sha256="+hex.EncodeToString(signNotification(secret, body)))
		}
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := client.Do(req)
		if err == nil {
			result.Status = response.StatusCode
			raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
			response.Body.Close()
			if result.Status < 200 || result.Status >= 300 {
				result.Error = "接收方未确认，HTTP " + strconv.Itoa(result.Status)
			} else if err != nil || !channelAcknowledged(channel.Type, raw) {
				result.Error = "通知服务未确认发送成功"
			} else {
				result.OK, result.State, result.Error = true, "delivered", ""
			}
		}
	}
	result.Time = time.Now().UTC()
	result.ElapsedMS = time.Since(begin).Milliseconds()
	return result
}

func channelAcknowledged(kind string, payload []byte) bool {
	if kind == "webhook" {
		return true
	}
	var result struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
		ErrCode    *int `json:"errcode"`
		OK         bool `json:"ok"`
	}
	if json.Unmarshal(payload, &result) != nil {
		return false
	}
	switch kind {
	case "bark":
		return result.Code != nil && *result.Code == 200
	case "feishu":
		if result.Code != nil {
			return *result.Code == 0
		}
		return result.StatusCode != nil && *result.StatusCode == 0
	case "wecom", "dingtalk":
		return result.ErrCode != nil && *result.ErrCode == 0
	case "telegram":
		return result.OK
	}
	return false
}
