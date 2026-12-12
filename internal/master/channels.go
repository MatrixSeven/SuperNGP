package master

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const notificationChannelKind = "notification-channel"

type notificationChannel struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Enabled      bool              `json:"enabled"`
	IsDefault    bool              `json:"isDefault"`
	SystemAlerts bool              `json:"systemAlerts"`
	Config       map[string]string `json:"config"`
	UpdatedAt    time.Time         `json:"updatedAt"`
}

type notificationChannelView struct {
	OldestPendingSeconds *int64 `json:"oldestPendingSeconds,omitempty"`
	notificationChannel
	Configured []string `json:"configured"`
}

func (c notificationChannel) view() notificationChannelView {
	view := notificationChannelView{notificationChannel: c, Configured: []string{}}
	view.Config = map[string]string{}
	for key, value := range c.Config {
		if value == "" {
			continue
		}
		if slices.Contains([]string{"group", "level", "sound"}, key) {
			view.Config[key] = value
		} else {
			view.Configured = append(view.Configured, key)
		}
	}
	slices.Sort(view.Configured)
	return view
}

func legacyNotificationChannel(kind, endpoint string, enabled bool) notificationChannel {
	name := "Bark"
	if kind == "webhook" {
		name = "通用 Webhook"
	}
	return notificationChannel{ID: kind, Name: name, Type: kind, Enabled: enabled, IsDefault: true,
		SystemAlerts: true, Config: map[string]string{"url": endpoint}, UpdatedAt: time.Now().UTC()}
}

func (s *Server) migrateNotificationChannels() error {
	return transaction(s.db, func(tx *sql.Tx) error {
		cfg, err := settings(tx)
		if err != nil {
			return err
		}
		for _, kind := range []string{"bark", "webhook"} {
			endpoint := cfg.endpoint(kind)
			if endpoint == "" {
				continue
			}
			if _, err := load[notificationChannel](tx, notificationChannelKind, kind); err == nil {
				continue
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			channel := legacyNotificationChannel(kind, endpoint, cfg.Enabled)
			if err := put(tx, notificationChannelKind, channel.ID, channel); err != nil {
				return err
			}
		}
		return nil
	})
}

func legacyChannelID(id string) bool {
	return id == "bark" || id == "webhook"
}

func syncLegacyChannels(tx *sql.Tx, current notificationSettings) error {
	for _, kind := range []string{"bark", "webhook"} {
		ch, err := load[notificationChannel](tx, notificationChannelKind, kind)
		if errors.Is(err, sql.ErrNoRows) {
			ch = legacyNotificationChannel(kind, "", current.Enabled)
		} else if err != nil {
			return err
		}
		if current.endpoint(kind) == "" {
			if ch.Config["url"] != "" {
				if err := remove(tx, notificationChannelKind, kind); err != nil {
					return err
				}
			}
			continue
		}
		ch.Config["url"], ch.Enabled, ch.SystemAlerts, ch.UpdatedAt = current.endpoint(kind), current.Enabled, true, time.Now().UTC()
		if err := put(tx, notificationChannelKind, ch.ID, ch); err != nil {
			return err
		}
	}
	return nil
}

func syncLegacySettings(tx *sql.Tx, channel notificationChannel, remove bool) error {
	if !legacyChannelID(channel.ID) {
		return nil
	}
	cfg, err := settings(tx)
	if err != nil {
		return err
	}
	endpoint := channel.Config["url"]
	if remove {
		endpoint = ""
	}
	if channel.ID == "bark" {
		cfg.BarkURL = endpoint
	} else {
		cfg.WebhookURL = endpoint
	}
	cfg.Enabled = false
	for _, kind := range []string{"bark", "webhook"} {
		c, err := load[notificationChannel](tx, notificationChannelKind, kind)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		cfg.Enabled = cfg.Enabled || c.Enabled
	}
	return put(tx, "system", "notifications", cfg)
}

func validateNotificationChannel(c *notificationChannel) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 100 {
		return problem(400, "请填写渠道名称，最多 100 个字符")
	}
	allowed := map[string][]string{
		"bark":     {"url", "group", "level", "sound"},
		"feishu":   {"url", "secret"},
		"wecom":    {"url"},
		"dingtalk": {"url", "secret"},
		"telegram": {"token", "chatId", "baseUrl"},
		"webhook":  {"url", "headers", "secret"},
	}
	fields, exists := allowed[c.Type]
	if !exists {
		return problem(400, "未知通知渠道类型")
	}
	for key, value := range c.Config {
		if !slices.Contains(fields, key) || len(value) > 8192 {
			return problem(400, "渠道配置字段无效")
		}
		c.Config[key] = strings.TrimSpace(value)
	}
	if c.Type != "telegram" {
		if _, ok := uptimeURL(c.Config["url"]); !ok || len(c.Config["url"]) > 2048 {
			return problem(400, "请填写有效的 HTTP(S) 通知地址")
		}
	}
	switch c.Type {
	case "bark":
		if !slices.Contains([]string{"", "active", "timeSensitive", "critical"}, c.Config["level"]) {
			return problem(400, "Bark 通知级别无效")
		}
	case "telegram":
		number, key, matched := strings.Cut(c.Config["token"], ":")
		if !matched || number == "" || key == "" || strings.ContainsAny(key, "/?#%\\ \r\n\t") ||
			strings.Trim(number, "0123456789") != "" || c.Config["chatId"] == "" {
			return problem(400, "请填写有效的 Telegram Bot Token 与 Chat ID")
		}
		if raw := c.Config["baseUrl"]; raw != "" {
			u, ok := uptimeURL(raw)
			if !ok || u.RawQuery != "" || u.ForceQuery {
				return problem(400, "Telegram 反代地址必须为 HTTP(S) URL，且不能带查询参数")
			}
		}
	case "webhook":
		if raw := c.Config["headers"]; raw != "" {
			var headers map[string]string
			if err := json.Unmarshal([]byte(raw), &headers); err != nil || !validateHeaders(headers) {
				return problem(400, "请求头应为名称到字符串值的 JSON 对象")
			}
		}
	}
	return nil
}

func mergeChannelConfig(old notificationChannel, new *notificationChannel) {
	merged := maps.Clone(old.Config)
	if merged == nil {
		merged = map[string]string{}
	}
	for key, value := range new.Config {
		if strings.TrimSpace(value) != "" || slices.Contains([]string{"group", "level", "sound"}, key) {
			merged[key] = value
		}
	}
	new.Config = merged
}

func (s *Server) channelRoutes() {
	s.route("GET /api/notification-channels", true, func(_ http.ResponseWriter, _ *http.Request) (any, error) {
		channels, err := list[notificationChannel](s.db, notificationChannelKind)
		if err != nil {
			return nil, err
		}
		pending, err := s.db.Query("SELECT channel,min(created) FROM notification_outbox GROUP BY channel")
		if err != nil {
			return nil, err
		}
		defer pending.Close()
		oldest := map[string]int64{}
		now := time.Now().Unix()
		for pending.Next() {
			var channel string
			var created int64
			if err := pending.Scan(&channel, &created); err != nil {
				return nil, err
			}
			oldest[channel] = max(now-created, 0)
		}
		rows := make([]notificationChannelView, 0, len(channels))
		for _, c := range channels {
			row := c.view()
			if elapsed, ok := oldest[c.ID]; ok {
				row.OldestPendingSeconds = &elapsed
			}
			rows = append(rows, row)
		}
		return rows, pending.Err()
	})
	s.route("POST /api/notification-channels", true, s.saveNotificationChannel)
	s.route("PUT /api/notification-channels/{id}", true, s.saveNotificationChannel)
	s.route("DELETE /api/notification-channels/{id}", true, s.deleteNotificationChannel)
	s.route("POST /api/notification-channels/test", true, s.testNotificationChannel)
	s.route("POST /api/notification-channels/{id}/test", true, s.testNotificationChannel)
}

func (s *Server) saveNotificationChannel(_ http.ResponseWriter, r *http.Request) (any, error) {
	var c notificationChannel
	if err := read(r, &c); err != nil {
		return nil, err
	}
	c.ID, c.UpdatedAt = r.PathValue("id"), time.Now().UTC()
	err := transaction(s.db, func(tx *sql.Tx) error {
		if c.ID == "" {
			c.ID = id()
		} else {
			old, err := load[notificationChannel](tx, notificationChannelKind, c.ID)
			if err != nil {
				return err
			}
			if c.Type != old.Type {
				return problem(400, "渠道类型固定，可新建不同类型的渠道")
			}
			mergeChannelConfig(old, &c)
		}
		if err := validateNotificationChannel(&c); err != nil {
			return err
		}
		if err := put(tx, notificationChannelKind, c.ID, c); err != nil {
			return err
		}
		return syncLegacySettings(tx, c, false)
	})
	if err == nil {
		s.wakeNotifications()
	}
	return c.view(), err
}

func (s *Server) deleteNotificationChannel(_ http.ResponseWriter, r *http.Request) (any, error) {
	u := s.uptime
	u.mu.Lock()
	defer u.mu.Unlock()
	id := r.PathValue("id")
	updated := map[string]uptimeMonitor{}
	err := transaction(s.db, func(tx *sql.Tx) error {
		c, err := load[notificationChannel](tx, notificationChannelKind, id)
		if err != nil {
			return err
		}
		if err := u.unbindChannel(tx, id, updated); err != nil {
			return err
		}
		if err := remove(tx, notificationChannelKind, id); err != nil {
			return err
		}
		return syncLegacySettings(tx, c, true)
	})
	if err == nil {
		for id, m := range updated {
			u.entries[id].monitor = m
		}
		s.wakeNotifications()
	}
	return ok(), err
}

// Caller holds the uptime lock until both the database and cache are updated.
func (u *uptimeService) unbindChannel(tx *sql.Tx, channelID string, updated map[string]uptimeMonitor) error {
	for _, e := range u.entries {
		m, found := updated[e.monitor.ID]
		if !found {
			m = e.monitor
		}
		if !slices.Contains(m.ChannelIDs, channelID) {
			continue
		}
		m.ChannelIDs = slices.DeleteFunc(slices.Clone(m.ChannelIDs), func(v string) bool { return v == channelID })
		if err := put(tx, uptimeKind, m.ID, m); err != nil {
			return err
		}
		updated[m.ID] = m
	}
	return nil
}

func (s *Server) testNotificationChannel(_ http.ResponseWriter, r *http.Request) (any, error) {
	channelID := r.PathValue("id")
	var c notificationChannel
	if r.ContentLength != 0 {
		if err := read(r, &c); err != nil {
			return nil, err
		}
	}
	if channelID != "" {
		old, err := load[notificationChannel](s.db, notificationChannelKind, channelID)
		if err != nil {
			return nil, err
		}
		if c.Type == "" {
			c = old
		} else {
			if c.Type != old.Type {
				return nil, problem(400, "渠道类型不匹配")
			}
			mergeChannelConfig(old, &c)
		}
	}
	c.ID = channelID
	if err := validateNotificationChannel(&c); err != nil {
		return nil, err
	}
	return s.sendTestChannel(r, c)
}

func setUptimeChannels(db queryer, c *uptimeConfig, useDefaults bool) error {
	channels, err := list[notificationChannel](db, notificationChannelKind)
	if err != nil {
		return err
	}
	if c.ChannelIDs == nil && useDefaults {
		for _, ch := range channels {
			if ch.IsDefault && ch.Enabled {
				c.ChannelIDs = append(c.ChannelIDs, ch.ID)
			}
		}
	}
	slices.Sort(c.ChannelIDs)
	c.ChannelIDs = slices.Compact(c.ChannelIDs)
	for _, id := range c.ChannelIDs {
		if !slices.ContainsFunc(channels, func(ch notificationChannel) bool { return ch.ID == id }) {
			return problem(400, "所选通知渠道已不存在")
		}
	}
	return nil
}
