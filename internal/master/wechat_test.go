package master

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtureAppSecret = "only-used-by-fake-provider"
const fixtureTicket = "00000000-0000-4000-8000-111111111111"

type wxFixture struct {
	t      *testing.T
	core   *Server
	panel  *httptest.Server
	client *http.Client
	mu     sync.Mutex
	proof  wechatResponse
	calls  int
}

func signedFixtureProof(user string, stamp time.Time) wechatResponse {
	s := strconv.FormatInt(stamp.Unix(), 10)
	d := sha256.Sum256([]byte(fixtureTicket + user + "100" + fixtureAppSecret + s))
	return wechatResponse{Status: 2, UserID: json.Number(user), Time: json.Number(s), Token: fixtureTicket, Sign: strings.ToUpper(hex.EncodeToString(d[:]))}
}
func newWX(t *testing.T) *wxFixture {
	t.Helper()
	f := &wxFixture{t: t, proof: signedFixtureProof("801", time.Now())}
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Query().Get("appId") != "100" || r.URL.Query().Get("envName") != "test" {
			t.Error("provider context mismatch")
		}
		var data wechatResponse
		switch r.URL.Path {
		case "/weapp/comm/wx/api/auth/qrcode/generate":
			data = wechatResponse{Status: 0, QRKey: fixtureTicket, URL: "https://fixture.test/qr"}
		case "/weapp/comm/wx/api/auth/qrcode/query":
			if r.URL.Query().Get("qrKey") != fixtureTicket {
				t.Error("QR key not bound")
			}
			data = f.proof
		case "/weapp/comm/wx/api/auth/wxenv/authorize":
			if r.Header.Get("token") != fixtureTicket || r.Header.Get("channel") != "fixture" || r.Header.Get("platform") != "wx-h5" {
				t.Error("mobile gateway ticket headers wrong")
			}
			data = f.proof
			f.calls++
		default:
			http.NotFound(w, r)
			return
		}
		send(w, r, 200, map[string]any{"code": 200, "data": data})
	}))
	t.Cleanup(provider.Close)
	f.panel = httptest.NewUnstartedServer(nil)
	origin := "http://" + f.panel.Listener.Addr().String()
	s, e := New(Options{DataDir: t.TempDir(), Wechat: WechatConfig{AppID: "100", AppSecret: fixtureAppSecret, AdminIDs: "801, 802", Environment: "test", ProviderURL: provider.URL, GatewayURL: provider.URL + "/weapp/comm/wx/login", Channel: "fixture", PublicOrigin: origin}})
	if e != nil {
		t.Fatal(e)
	}
	f.core = s
	s.wechat.client.Transport = provider.Client().Transport
	f.panel.Config.Handler = s
	f.panel.Start()
	jar, _ := cookiejar.New(nil)
	f.client = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(func() { f.panel.Close(); s.Close() })
	return f
}
func (f *wxFixture) call(method, path string, code int, out any) *http.Response {
	f.t.Helper()
	req, err := http.NewRequest(method, f.panel.URL+path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != code {
		f.t.Fatalf("%s wanted %d, got %d", path, code, resp.StatusCode)
	}
	if out != nil {
		if e := json.NewDecoder(resp.Body).Decode(out); e != nil {
			f.t.Fatal(e)
		}
	}
	return resp
}
func (f *wxFixture) qr() string {
	f.t.Helper()
	var qr struct {
		ID  string
		URL string
		TTL int `json:"expires_in"`
	}
	f.call("POST", "/api/auth/wechat/qr", 200, &qr)
	if qr.ID == "" || qr.URL != "https://fixture.test/qr" || qr.TTL != 120 {
		f.t.Fatal("missing QR fields")
	}
	return qr.ID
}
func (f *wxFixture) poll(id, want string) {
	f.t.Helper()
	var v struct{ Status string }
	f.call("GET", "/api/auth/wechat/qr/"+id, 200, &v)
	if v.Status != want {
		f.t.Fatalf("poll = %q, want %q", v.Status, want)
	}
}
func TestWechatQRAllowsOnlyFreshSignedAllowlistedProof(t *testing.T) {
	f := newWX(t)
	var options map[string]bool
	f.call("GET", "/api/auth/wechat", 200, &options)
	if !options["enabled"] || !options["mobile"] {
		t.Fatal("configured features disabled")
	}
	check := func(proof wechatResponse, want string) {
		f.t.Helper()
		f.mu.Lock()
		f.proof = proof
		f.mu.Unlock()
		f.poll(f.qr(), want)
	}
	check(signedFixtureProof("803", time.Now()), "denied")
	invalid := signedFixtureProof("801", time.Now())
	invalid.Sign = strings.Repeat("A", 64)
	check(invalid, "invalid")
	check(signedFixtureProof("801", time.Now().Add(-time.Minute)), "invalid")
	f.call("GET", "/api/session", 401, nil)
	flow := f.qr()
	f.core.wechat.mu.Lock()
	expired := f.core.wechat.flows[flow]
	expired.expires = time.Now().Add(-time.Second)
	f.core.wechat.flows[flow] = expired
	f.core.wechat.mu.Unlock()
	f.poll(flow, "expired")
	proof := signedFixtureProof("802", time.Now())
	f.mu.Lock()
	f.proof = proof
	f.mu.Unlock()
	flow = f.qr()
	// Only the same browser can exchange this scan for an admin session.
	other, _ := http.Get(f.panel.URL + "/api/auth/wechat/qr/" + flow)
	var denied struct{ Status string }
	_ = json.NewDecoder(other.Body).Decode(&denied)
	other.Body.Close()
	if denied.Status != "expired" {
		t.Fatal("flow leaked across browsers")
	}
	f.poll(flow, "confirmed")
	var session struct{ Username string }
	f.call("GET", "/api/session", 200, &session)
	if session.Username != "admin" {
		t.Fatal("WeChat did not create the ordinary admin session")
	}
	f.poll(flow, "expired")
	f.call("POST", "/api/logout", 200, nil)
	check(proof, "invalid")
	f.call("GET", "/api/session", 401, nil)
}
func TestWechatMobileTicketAndFinishSingleUse(t *testing.T) {
	f := newWX(t)
	start := func() string {
		resp := f.call("GET", "/api/auth/wechat/start?next=%23services", 303, nil)
		gw, e := url.Parse(resp.Header.Get("Location"))
		if e != nil || gw.Path != "/weapp/comm/wx/login" || gw.Query().Get("channel") != "fixture" {
			t.Fatal("gateway redirect invalid")
		}
		cb, e := url.Parse(gw.Query().Get("nextUrl"))
		if e != nil || cb.Path != "/auth/wechat/callback" {
			t.Fatal("callback invalid")
		}
		return cb.Query().Get("state")
	}
	callback := func(state string) *url.URL {
		f.t.Helper()
		resp := f.call("GET", "/auth/wechat/callback?state="+url.QueryEscape(state)+"&token="+fixtureTicket+"%7C", 303, nil)
		next, e := url.Parse(resp.Header.Get("Location"))
		if e != nil {
			f.t.Fatal(e)
		}
		return next
	}
	state := start()
	next := callback(state)
	if next.Query().Get("wechat") != "ready" || next.Query().Get("state") != state || next.Fragment != "services" {
		t.Fatal("mobile not ready")
	}
	f.call("GET", "/api/session", 401, nil)
	f.call("POST", "/api/auth/wechat/finish?state="+state, 200, nil)
	f.call("GET", "/api/session", 200, nil)
	f.call("POST", "/api/auth/wechat/finish?state="+state, 409, nil)
	f.call("POST", "/api/logout", 200, nil)
	if next = callback(start()); next.Query().Get("wechat") != "invalid" {
		t.Fatal("gateway ticket replay accepted")
	}
	f.mu.Lock()
	count := f.calls
	f.mu.Unlock()
	if count != 1 {
		t.Fatal("gateway replay reached provider")
	}
}
func TestWechatDisabledAndIncompleteConfiguration(t *testing.T) {
	f := newFixture(t)
	var status map[string]bool
	f.call("GET", "/api/auth/wechat", nil, 200, "", &status)
	if status["enabled"] {
		t.Fatal("WeChat auto-enabled")
	}
	f.call("POST", "/api/auth/wechat/qr", nil, 503, "", nil)
	if _, e := newWechatLogin(WechatConfig{AppID: "100", AppSecret: fixtureAppSecret}); e == nil {
		t.Fatal("missing admin allowlist accepted")
	}
	if _, e := newWechatLogin(WechatConfig{AppID: "100", AppSecret: fixtureAppSecret, AdminIDs: "81", ProviderURL: "http://example.com"}); e == nil {
		t.Fatal("public HTTP provider accepted")
	}
}

func TestWechatQuotaHonorsTrustedIngress(t *testing.T) {
	login := wechatLogin{flows: map[string]wechatFlow{}}
	begin := func(unix bool, source string, want bool) string {
		t.Helper()
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "192.0.2.1:4500"
		if unix {
			req.RemoteAddr = "@"
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.UnixAddr{Name: "/test.sock", Net: "unix"}))
		}
		req.Header.Set("X-Real-IP", source)
		key, _ := login.begin(req, "qr", "", wechatQRTTL)
		if (key != "") != want {
			t.Fatalf("unexpected quota unix=%t ip=%s", unix, source)
		}
		return key
	}
	var key string
	for range 8 {
		key = begin(true, "192.0.2.1", true)
	}
	begin(true, "::ffff:192.0.2.1", false)
	begin(false, "192.0.2.2", false)
	begin(true, "192.0.2.2", true)
	expired := login.flows[key]
	expired.expires = time.Now().Add(-time.Second)
	login.flows[key] = expired
	begin(false, "192.0.2.3", true)
	for i := 3; len(login.flows) < 256; i++ {
		begin(true, fmt.Sprintf("2001:db8::%x", i), true)
	}
	begin(true, "2001:db8::1000", false)
}
