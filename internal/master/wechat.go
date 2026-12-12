package master

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	wechatCookie       = "ngp_wechat_flow"
	wechatQRTTL        = 120 * time.Second
	wechatFlowTTL      = 3 * time.Minute
	wechatPollDelay    = 2 * time.Second
	wechatCallbackPath = "/auth/wechat/callback"
)

var (
	decimalID    = regexp.MustCompile(`^[0-9]{1,40}$`)
	wechatTicket = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	panelHash    = regexp.MustCompile(`^#[a-z][a-z0-9-]{0,31}(\?[^#\x00-\x20\x7f\\]*)?$`)
	tailnetRange = netip.MustParsePrefix("100.64.0.0/10")
)

type WechatConfig struct {
	AppID, AppSecret, AdminIDs, Environment, ProviderURL, GatewayURL, Channel, PublicOrigin string
}

type wechatLogin struct {
	allowlist                 map[string]bool
	config                    WechatConfig
	provider, gateway, origin *url.URL
	client                    *http.Client
	mu                        sync.Mutex
	flows                     map[string]wechatFlow
}

type wechatFlow struct {
	kind, nonce, address, host, qrKey, hash string
	inviteKey, userID                       string
	started, expires, pollAfter             time.Time
	busy                                    bool
}

type wechatResponse struct {
	Status int         `json:"status"`
	QRKey  string      `json:"qrKey"`
	URL    string      `json:"url"`
	UserID json.Number `json:"userId"`
	Token  string      `json:"token"`
	Time   json.Number `json:"time"`
	Sign   string      `json:"sign"`
}

func newWechatLogin(cfg WechatConfig) (*wechatLogin, error) {
	if cfg.AppID == "" && cfg.AppSecret == "" && cfg.AdminIDs == "" {
		return nil, nil
	}
	if !decimalID.MatchString(cfg.AppID) || cfg.AppSecret == "" || cfg.AdminIDs == "" {
		return nil, errors.New("WeChat requires a numeric app ID, app secret and allowlisted admin ID")
	}
	allowed := map[string]bool{}
	for _, entry := range strings.Split(cfg.AdminIDs, ",") {
		id := strings.TrimSpace(entry)
		if !decimalID.MatchString(id) {
			return nil, errors.New("invalid WeChat administrator allowlist")
		}
		allowed[id] = true
	}
	if cfg.Environment == "" {
		cfg.Environment = "prod"
	}
	if cfg.ProviderURL == "" || cfg.GatewayURL == "" || cfg.Channel == "" {
		return nil, errors.New("WeChat requires a provider URL, gateway URL and channel")
	}
	switch cfg.Environment {
	case "dev", "test", "prod":
	default:
		return nil, errors.New("WeChat environment must be dev, test or prod")
	}
	provider, gateway, origin := wechatURL(cfg.ProviderURL), wechatURL(cfg.GatewayURL), wechatURL(cfg.PublicOrigin)
	if provider == nil || provider.Scheme != "https" || provider.Path != "" ||
		gateway == nil || gateway.Scheme != "https" || gateway.Path != "/weapp/comm/wx/login" ||
		(cfg.PublicOrigin != "" && (origin == nil || origin.Path != "" || (origin.Scheme == "http" && !privateWechatHost(origin.Hostname())))) {
		return nil, errors.New("invalid WeChat provider, gateway, channel or public origin")
	}
	return &wechatLogin{
		config: cfg, allowlist: allowed, provider: provider, gateway: gateway, origin: origin,
		client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		flows: make(map[string]wechatFlow),
	}, nil
}

func wechatURL(value string) *url.URL {
	u, err := url.Parse(strings.TrimSuffix(value, "/"))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	return u
}

func privateWechatHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || err == nil && (ip.IsLoopback() || ip.IsPrivate() || tailnetRange.Contains(ip))
}

func wechatSameOrigin(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "cross-site" || site == "same-site" {
		return false
	}
	if v := r.Header.Get("Origin"); v != "" {
		u := wechatURL(v)
		return u != nil && u.Path == "" && strings.EqualFold(u.Host, r.Host)
	}
	return true
}

func (a *wechatLogin) onPublicHost(r *http.Request) bool {
	return a.origin != nil && strings.EqualFold(r.Host, a.origin.Host)
}

func (a *wechatLogin) cookie(w http.ResponseWriter, r *http.Request, nonce string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: wechatCookie, Value: nonce, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || a.onPublicHost(r) && a.origin.Scheme == "https", MaxAge: maxAge,
	})
}

func (a *wechatLogin) begin(r *http.Request, kind, hash string, ttl time.Duration) (string, wechatFlow) {
	now := time.Now()
	old, _ := r.Cookie(wechatCookie)
	addr := consoleClientIP(r).String()
	a.mu.Lock()
	defer a.mu.Unlock()
	active := 0
	for id, flow := range a.flows {
		if !now.Before(flow.expires) || (old != nil && old.Value == flow.nonce && !flow.busy) {
			delete(a.flows, id)
		} else if flow.address == addr {
			active++
		}
	}
	if len(a.flows) >= 256 || active >= 8 {
		return "", wechatFlow{}
	}
	id := rand.Text()
	flow := wechatFlow{kind: kind, started: now, nonce: rand.Text(), address: addr, host: r.Host, hash: hash, expires: now.Add(ttl), busy: true}
	a.flows[id] = flow
	return id, flow
}

func (a *wechatLogin) checkout(r *http.Request, id, kind string) (wechatFlow, string) {
	cookie, err := r.Cookie(wechatCookie)
	if err != nil {
		return wechatFlow{}, "expired"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	flow, ok := a.flows[id]
	if !ok || flow.kind != kind || !strings.EqualFold(flow.host, r.Host) ||
		!hmac.Equal([]byte(flow.nonce), []byte(cookie.Value)) || !time.Now().Before(flow.expires) {
		return wechatFlow{}, "expired"
	}
	if flow.busy || time.Now().Before(flow.pollAfter) {
		return wechatFlow{}, "pending"
	}
	flow.busy = true
	a.flows[id] = flow
	return flow, ""
}

func (a *wechatLogin) settle(id string, flow wechatFlow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if flow.kind == "" {
		delete(a.flows, id)
	} else if _, ok := a.flows[id]; ok {
		flow.busy = false
		a.flows[id] = flow
	}
}

func (a *wechatLogin) authorize(ctx context.Context, operation, field, value, ticket string) (wechatResponse, error) {
	params := url.Values{"appId": {a.config.AppID}, "envName": {a.config.Environment}}
	if field != "" {
		params.Set(field, value)
	}
	endpoint := *a.provider
	endpoint.Path = "/weapp/comm/wx/api/auth/" + operation
	endpoint.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return wechatResponse{}, err
	}
	if ticket != "" {
		req.Header.Set("token", ticket)
		req.Header.Set("channel", a.config.Channel)
		req.Header.Set("platform", "wx-h5")
	}
	response, err := a.client.Do(req)
	if err != nil {
		return wechatResponse{}, err
	}
	defer response.Body.Close()
	const maxBody = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	var payload struct {
		Code int             `json:"code"`
		Data *wechatResponse `json:"data"`
	}
	if err != nil || response.StatusCode != 200 || len(raw) > maxBody ||
		json.Unmarshal(raw, &payload) != nil || payload.Code != 200 || payload.Data == nil {
		return wechatResponse{}, errors.New("invalid WeChat provider response")
	}
	return *payload.Data, nil
}

func (a *wechatLogin) proofStatus(v wechatResponse) string {
	stamp, err := strconv.ParseInt(v.Time.String(), 10, 64)
	now := time.Now().Unix()
	if err != nil || stamp < now-30 || stamp > now+30 ||
		!decimalID.MatchString(v.UserID.String()) || !wechatTicket.MatchString(v.Token) {
		return "invalid"
	}
	digest := sha256.Sum256([]byte(v.Token + v.UserID.String() + a.config.AppID + a.config.AppSecret + v.Time.String()))
	if !hmac.Equal([]byte(v.Sign), []byte(strings.ToUpper(hex.EncodeToString(digest[:])))) {
		return "invalid"
	}
	return "confirmed"
}

func (s *Server) wechatStatus(w http.ResponseWriter, r *http.Request) {
	send(w, r, 200, map[string]bool{
		"enabled": s.wechat != nil,
		"mobile":  s.wechat != nil && s.wechat.onPublicHost(r),
	})
}

func (s *Server) wechatQR(w http.ResponseWriter, r *http.Request) {
	if !wechatSameOrigin(r) {
		wechatError(w, r, 403, "请从当前后台发起登录")
		return
	}
	a := s.wechat
	var input struct{ Invite string }
	if r.ContentLength != 0 {
		if err := read(r, &input); err != nil {
			code, msg := statusOf(err)
			wechatError(w, r, code, msg)
			return
		}
	}
	invite, err := invitationKey(s.db, input.Invite)
	if err != nil {
		code, msg := statusOf(err)
		wechatError(w, r, code, msg)
		return
	}
	id, flow := a.begin(r, "qr", "", wechatQRTTL)
	if id == "" {
		wechatError(w, r, 429, "微信登录请求过多，请稍后再试")
		return
	}
	data, err := a.authorize(r.Context(), "qrcode/generate", "", "", "")
	qr, parseErr := url.Parse(data.URL)
	if err != nil || data.Status != 0 || !wechatTicket.MatchString(data.QRKey) ||
		parseErr != nil || qr.Scheme != "https" || qr.Hostname() == "" || qr.User != nil {
		a.settle(id, wechatFlow{})
		wechatError(w, r, 502, "微信二维码暂时不可用，请稍后再试")
		return
	}
	flow.qrKey = data.QRKey
	flow.inviteKey = invite
	flow.expires = time.Now().Add(wechatQRTTL)
	a.settle(id, flow)
	a.cookie(w, r, flow.nonce, int(wechatQRTTL.Seconds()))
	send(w, r, 200, map[string]any{"id": id, "url": data.URL, "expires_in": int(wechatQRTTL.Seconds())})
}

func (s *Server) wechatPoll(w http.ResponseWriter, r *http.Request) {
	a := s.wechat
	id := r.PathValue("id")
	flow, status := a.checkout(r, id, "qr")
	if status != "" {
		send(w, r, 200, map[string]string{"status": status})
		return
	}
	started := flow.started
	flow.pollAfter = time.Now().Add(wechatPollDelay)
	defer func() { a.settle(id, flow) }()
	data, err := a.authorize(r.Context(), "qrcode/query", "qrKey", flow.qrKey, "")
	var userID string
	switch {
	case err != nil:
		wechatError(w, r, 502, "微信状态暂时不可用，请稍后再试")
		return
	case !time.Now().Before(flow.expires):
		status = "expired"
	case data.Status == 0:
		status = "pending"
	case data.Status == 1:
		status = "scanned"
	case data.Status == 2:
		userID, status = s.verifyWechatProof(data, flow.inviteKey)
	default:
		status = "expired"
	}
	if status != "pending" && status != "scanned" {
		flow = wechatFlow{}
		a.cookie(w, r, "", -1)
	}
	result := map[string]string{"status": status}
	if status == "confirmed" {
		if err := s.startSessionAt(w, r, userID, started, nil); err != nil {
			code, msg := statusOf(err)
			wechatError(w, r, code, msg)
			return
		}
		send(w, r, 200, result)
		return
	}
	send(w, r, 200, result)
}

func (s *Server) wechatStart(w http.ResponseWriter, r *http.Request) {
	a := s.wechat
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !a.onPublicHost(r) || !wechatSameOrigin(r) {
		wechatError(w, r, 403, "请从配置的后台入口发起微信授权")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		wechatError(w, r, 400, "微信授权请求无效")
		return
	}
	invite, err := invitationKey(s.db, r.PostForm.Get("invite"))
	if err != nil {
		http.Redirect(w, r, "/?wechat=invite_invalid", http.StatusSeeOther)
		return
	}
	hash := r.Form.Get("next")
	if len(hash) > 1500 || !panelHash.MatchString(hash) {
		hash = ""
	}
	id, flow := a.begin(r, "mobile", hash, wechatFlowTTL)
	if id == "" {
		wechatError(w, r, 429, "微信登录请求过多，请稍后再试")
		return
	}
	flow.inviteKey = invite
	a.settle(id, flow)
	callback := *a.origin
	callback.Path = wechatCallbackPath
	callback.RawQuery = url.Values{"state": {id}}.Encode()
	gateway := *a.gateway
	gateway.RawQuery = url.Values{"channel": {a.config.Channel}, "type": {"snsapi_base"}, "nextUrl": {callback.String()}}.Encode()
	a.cookie(w, r, flow.nonce, int(wechatFlowTTL.Seconds())+30)
	http.Redirect(w, r, gateway.String(), http.StatusSeeOther)
}

func (s *Server) wechatCallback(w http.ResponseWriter, r *http.Request) {
	a := s.wechat
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := r.URL.Query()
	id := q.Get("state")
	if !a.onPublicHost(r) || len(q["state"]) != 1 {
		http.Redirect(w, r, "/?wechat=expired", http.StatusSeeOther)
		return
	}
	flow, status := a.checkout(r, id, "mobile")
	if status != "" {
		http.Redirect(w, r, "/?wechat=expired", http.StatusSeeOther)
		return
	}
	defer func() { a.settle(id, flow) }()
	hash := flow.hash
	ticket := strings.TrimSuffix(q.Get("token"), "|")
	switch {
	case len(q["token"]) != 1 || !wechatTicket.MatchString(ticket):
		status = "invalid"
	default:
		flow.userID, status = s.exchangeWechatTicket(r.Context(), ticket, flow.inviteKey, flow.expires)
	}
	if status == "confirmed" && time.Now().Before(flow.expires) {
		flow.kind, flow.expires = "mobile-ready", time.Now().Add(30*time.Second)
		http.Redirect(w, r, "/?"+url.Values{"wechat": {"ready"}, "state": {id}}.Encode()+hash, http.StatusSeeOther)
		return
	}
	if status == "confirmed" {
		status = "expired"
	}
	flow = wechatFlow{}
	a.cookie(w, r, "", -1)
	http.Redirect(w, r, "/?"+url.Values{"wechat": {status}}.Encode()+hash, http.StatusSeeOther)
}

func (s *Server) exchangeWechatTicket(ctx context.Context, ticket, inviteKey string, expires time.Time) (string, string) {
	// A gateway ticket is valid for 24 h. Reserve before exchange against replay
	// across simultaneous callbacks and process restarts.
	if status := s.consumeWechatToken("ticket:"+ticket, 24*time.Hour); status != "" {
		return "", status
	}
	data, err := s.wechat.authorize(ctx, "wxenv/authorize", "", "", ticket)
	if err != nil || data.Status != 2 {
		return "", "unavailable"
	}
	if !time.Now().Before(expires) {
		return "", "expired"
	}
	return s.verifyWechatProof(data, inviteKey)
}

func (s *Server) wechatFinish(w http.ResponseWriter, r *http.Request) {
	a := s.wechat
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !a.onPublicHost(r) || !wechatSameOrigin(r) {
		wechatError(w, r, 403, "请从当前后台完成登录")
		return
	}
	id := r.URL.Query().Get("state")
	flow, status := a.checkout(r, id, "mobile-ready")
	if status != "" {
		wechatError(w, r, 409, "微信授权已失效，请重新登录")
		return
	}
	a.settle(id, wechatFlow{})
	a.cookie(w, r, "", -1)
	user, err := load[consoleUser](s.db, consoleUserKind, flow.userID)
	if err == nil {
		err = s.startSessionAt(w, r, user.ID, flow.started, nil)
	}
	if err != nil {
		code, msg := statusOf(err)
		wechatError(w, r, code, msg)
		return
	}
	send(w, r, 200, map[string]string{"username": user.Name, "version": s.opts.Version})
}

func (s *Server) consumeWechatToken(key string, ttl time.Duration) string {
	now := time.Now()
	used := false
	err := transaction(s.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM wechat_tickets WHERE expires<=?", now.Unix()); err != nil {
			return err
		}
		result, err := tx.Exec("INSERT OR IGNORE INTO wechat_tickets(digest,expires) VALUES(?,?)", hash(key), now.Add(ttl).Unix())
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		used = inserted == 0
		return err
	})
	if err != nil {
		return "unavailable"
	}
	if used {
		return "invalid"
	}
	return ""
}
func (s *Server) verifyWechatProof(data wechatResponse, inviteKey string) (string, string) {
	if state := s.wechat.proofStatus(data); state != "confirmed" {
		return "", state
	}
	if state := s.consumeWechatToken("proof:"+data.Sign, 2*time.Minute); state != "" {
		return "", state
	}
	return s.bindWechatIdentity(data.UserID.String(), inviteKey)
}
func wechatError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	send(w, r, code, map[string]string{"error": msg})
}
func (s *Server) wechatRoutes() {
	for pattern, fn := range map[string]http.HandlerFunc{
		"GET /api/auth/wechat":         s.wechatStatus,
		"POST /api/auth/wechat/qr":     s.wechatQR,
		"GET /api/auth/wechat/qr/{id}": s.wechatPoll,
		"GET /api/auth/wechat/start":   s.wechatStart,
		"POST /api/auth/wechat/start":  s.wechatStart,
		"GET /auth/wechat/callback":    s.wechatCallback,
		"POST /api/auth/wechat/finish": s.wechatFinish,
	} {
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if !s.consoleIP.allowed(r) {
				wechatError(w, r, 403, "当前 IP 不在控制台白名单内")
				return
			}
			if s.wechat == nil && pattern != "GET /api/auth/wechat" {
				wechatError(w, r, 503, "微信登录尚未配置")
				return
			}
			fn(w, r)
		})
	}
}
