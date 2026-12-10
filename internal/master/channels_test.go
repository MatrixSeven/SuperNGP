package master

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotificationChannelPayloads(t *testing.T) {
	f := newFixture(t)
	const secret = "fixture-signature"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Error(err)
			return
		}
		if !strings.Contains(r.Header.Get("Idempotency-Key"), "-") {
			t.Error("missing idempotency key")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bark":
			if payload["group"] != "Fixture" || payload["level"] != "critical" || payload["sound"] != "bell" {
				t.Errorf("invalid Bark payload: %v", payload)
			}
			io.WriteString(w, `{"code":200}`)
		case "/feishu":
			stamp, _ := payload["timestamp"].(string)
			sig := base64.StdEncoding.EncodeToString(signNotification(stamp+"\n"+secret, nil))
			if payload["msg_type"] != "interactive" || stamp == "" || payload["sign"] != sig {
				t.Error("invalid Feishu signature or card")
			}
			io.WriteString(w, `{"code":0}`)
		case "/wecom":
			if payload["msgtype"] != "markdown" {
				t.Error("invalid WeCom payload")
			}
			io.WriteString(w, `{"errcode":0}`)
		case "/dingtalk":
			query := r.URL.Query()
			stamp := query.Get("timestamp")
			sig := base64.StdEncoding.EncodeToString(signNotification(secret, []byte(stamp+"\n"+secret)))
			if stamp == "" || query.Get("sign") != sig || payload["msgtype"] != "markdown" {
				t.Error("invalid DingTalk signature or payload")
			}
			io.WriteString(w, `{"errcode":0}`)
		case "/telegram/bot123:test-key/sendMessage":
			if payload["parse_mode"] != "HTML" || payload["chat_id"] != "-1001" {
				t.Error("invalid Telegram payload")
			}
			io.WriteString(w, `{"ok":true}`)
		case "/webhook":
			if r.Header.Get("X-Super-NGP-Signature") != "sha256="+hex.EncodeToString(signNotification(secret, body)) ||
				r.Header.Get("Authorization") != "Bearer fixture-auth" || payload["type"] != "notification_test" {
				t.Error("invalid webhook payload, headers, or signature")
			}
		case "/failed":
			io.WriteString(w, `{"errcode":40013}`)
		default:
			t.Error("unexpected notification endpoint")
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	channelsPath := "/api/notification-channels"
	for kind, config := range map[string]map[string]string{
		"bark":     {"url": fake.URL + "/bark", "group": "Fixture", "level": "critical", "sound": "bell"},
		"feishu":   {"url": fake.URL + "/feishu", "secret": secret},
		"wecom":    {"url": fake.URL + "/wecom"},
		"dingtalk": {"url": fake.URL + "/dingtalk", "secret": secret},
		"telegram": {"baseUrl": fake.URL + "/telegram", "token": "123:test-key", "chatId": "-1001"},
		"webhook":  {"url": fake.URL + "/webhook", "secret": secret, "headers": `{"Authorization":"Bearer fixture-auth"}`},
	} {
		var receipt deliveryReceipt
		channel := notificationChannel{Name: kind, Type: kind, Enabled: true, Config: config}
		f.call("POST", channelsPath+"/test", channel, 200, "", &receipt)
		if !receipt.OK || receipt.Status != 200 || receipt.ChannelType != kind {
			t.Fatalf("%s unsaved test = %+v", kind, receipt)
		}
		var saved notificationChannelView
		body := f.call("POST", channelsPath, channel, 200, "", &saved)
		if saved.ID == "" || len(saved.Configured) == 0 || strings.Contains(string(body), "fixture-auth") ||
			strings.Contains(string(body), secret) || strings.Contains(string(body), "123:test-key") ||
			strings.Contains(string(body), fake.URL) {
			t.Fatalf("unredacted or incomplete channel %s: %s", kind, body)
		}
		channel.Config = nil
		f.call("PUT", channelsPath+"/"+saved.ID, channel, 200, "", nil)
		f.call("POST", channelsPath+"/"+saved.ID+"/test", nil, 200, "", &receipt)
		if !receipt.OK || receipt.Channel != saved.ID {
			t.Fatalf("%s saved test = %+v", kind, receipt)
		}
	}
	var failed deliveryReceipt
	f.call("POST", channelsPath+"/test", notificationChannel{Name: "Provider error", Type: "wecom", Config: map[string]string{"url": fake.URL + "/failed"}}, 200, "", &failed)
	if failed.OK || failed.Status != 200 || failed.Error == "" {
		t.Fatalf("expected provider failure, got %+v", failed)
	}
}

func TestNotificationChannelsMigrateLegacySettings(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy := notificationSettings{Enabled: true, BarkURL: "https://example.test/key", WebhookURL: "https://example.test/hook"}
	if err := put(db, "system", "notifications", legacy); err != nil {
		t.Fatal(err)
	}
	db.Close()
	f := fixtureAt(t, dir)
	var channels []notificationChannelView
	raw := f.call("GET", "/api/notification-channels", nil, 200, "", &channels)
	if len(channels) != 2 || strings.Contains(string(raw), "example.test") {
		t.Fatalf("bad migrated channel view: %s", raw)
	}
	for _, c := range channels {
		if !c.Enabled || !c.IsDefault || !c.SystemAlerts || !legacyChannelID(c.ID) {
			t.Fatalf("incorrect migrated channel %+v", c)
		}
	}
	var old map[string]bool
	f.call("GET", "/api/notifications", nil, 200, "", &old)
	if !old["enabled"] || !old["barkConfigured"] || !old["webhookConfigured"] {
		t.Fatalf("legacy compatibility failed: %v", old)
	}
	f.call("DELETE", "/api/notification-channels/bark", nil, 200, "", nil)
	f.call("GET", "/api/notifications", nil, 200, "", &old)
	if old["barkConfigured"] || !old["webhookConfigured"] {
		t.Fatalf("old view did not follow delete: %v", old)
	}
	if err := f.core.migrateNotificationChannels(); err != nil {
		t.Fatal(err)
	}
	f.call("GET", "/api/notification-channels", nil, 200, "", &channels)
	if len(channels) != 1 || channels[0].ID != "webhook" {
		t.Fatalf("migration duplicated or restored deleted items: %+v", channels)
	}
}
