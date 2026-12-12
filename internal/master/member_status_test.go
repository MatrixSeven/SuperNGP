package master

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMemberPauseRevokesSessionsAndLogins(t *testing.T) {
	f := newFixture(t)
	member := consoleUser{ID: "test-member", Name: "小林", Invited: true}
	if err := put(f.core.db, consoleUserKind, member.ID, member); err != nil {
		t.Fatal(err)
	}
	browser := func() fixture {
		b := *f
		jar, _ := cookiejar.New(nil)
		b.client = &http.Client{Jar: jar}
		b.authenticate(member.ID)
		return b
	}
	a, b := browser(), browser()
	credentials := passwordInput{"test-member", "long-test-password"}
	a.call("PUT", "/api/account/password", credentials, 200, "", nil)
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": true}, 200, "", nil)
	path := "/api/account/members/"
	pause := map[string]bool{"disabled": true, "confirm": true}
	a.call("PUT", path+member.ID, pause, 409, "", nil)
	f.call("PUT", path+member.ID, map[string]bool{"disabled": true}, 400, "", nil)
	f.call("PUT", path+member.ID, pause, 409, "", nil) // only one usable login
	f.call("PUT", "/api/account/password", passwordInput{"test-owner", "long-test-password"}, 200, "", nil)
	begun := time.Now()
	var change memberChange
	f.call("PUT", path+member.ID, pause, 200, "", &change)
	if change.ActorID != legacyConsoleUser || change.Removed != 2 || !change.Disabled {
		t.Fatalf("audit: %+v", change)
	}
	for _, c := range []fixture{a, b} {
		c.call("GET", "/api/session", nil, 401, "", nil)
	}
	f.call("GET", "/api/session", nil, 200, "", nil)
	a.call("POST", "/api/login", credentials, 401, "", nil)
	if err := f.core.beginRestore("members"); err != nil {
		t.Fatal(err)
	}
	f.authenticate(legacyConsoleUser)
	a.call("POST", "/api/login", credentials, 401, "", nil)
	f.call("PUT", path+member.ID, map[string]bool{"disabled": false, "confirm": true}, 200, "", nil)
	invoked := false
	_, err := f.core.startSession(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), member.ID, begun, func(*sql.Tx) error { invoked = true; return nil })
	if err == nil || invoked {
		t.Fatal("accepted stale in-flight login")
	}
	var login struct{ Username string }
	a.call("POST", "/api/login", credentials, 200, "", &login)
	if login.Username != member.Name {
		t.Fatalf("login returned username %q", login.Username)
	}
	a.call("PUT", path+legacyConsoleUser, pause, 200, "", nil)
	f.call("GET", "/api/session", nil, 401, "", nil)
	changes, err := list[memberChange](f.core.db, memberAuditKind)
	if err != nil || len(changes) != 3 || changes[2].ActorID != member.ID {
		t.Fatalf("changes=%+v, err=%v", changes, err)
	}
}

func TestMemberProtectsLegacyPasskeyAndInvalidatesOpenFlow(t *testing.T) {
	f := newFixture(t)
	const origin = "https://console.example.org"
	p, err := newPasskeyService(f.core.db, origin)
	if err != nil {
		t.Fatal(err)
	}
	f.core.passkeys = p
	member := consoleUser{ID: "test-member", Name: "同事"}
	if err := put(f.core.db, consoleUserKind, member.ID, member); err != nil {
		t.Fatal(err)
	}
	// Older passkeys omit userId and belong to the original operator.
	legacy := passkeyRecord{passkeySummary: passkeySummary{ID: "original"}}
	if err := put(f.core.db, passkeyKind, legacy.ID, legacy); err != nil {
		t.Fatal(err)
	}
	f.authenticate(member.ID)
	path := "/api/account/members/" + legacyConsoleUser
	pause := map[string]bool{"disabled": true, "confirm": true}
	f.call("PUT", path, pause, 409, "", nil)
	other := passkeyRecord{passkeySummary: passkeySummary{ID: "second"}, UserID: member.ID}
	if err := put(f.core.db, passkeyKind, other.ID, other); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+passkeyLoginPath+"/options", nil)
	resp := httptest.NewRecorder()
	if _, err := f.core.passkeyLoginOptions(resp, req); err != nil {
		t.Fatal(err)
	}
	f.call("PUT", path, pause, 200, "", nil)
	f.call("PUT", path, map[string]bool{"disabled": false, "confirm": true}, 200, "", nil)
	finish := httptest.NewRequest("POST", origin+passkeyLoginPath+"/finish", nil)
	finish.AddCookie(resp.Result().Cookies()[0])
	flow, err := p.consumeFlow(httptest.NewRecorder(), finish, passkeyLoginPath, "")
	if err != nil || flow.started.IsZero() {
		t.Fatalf("missing passkey login start: %v", err)
	}
	if _, err := f.core.startSession(httptest.NewRecorder(), finish, legacy.owner(), flow.started, nil); err == nil {
		t.Fatal("accepted login from before suspension")
	}
	if name, err := f.core.startSession(httptest.NewRecorder(), finish, legacy.owner(), time.Now(), nil); err != nil || name != f.core.opts.Username {
		t.Fatalf("new login name=%q error=%v", name, err)
	}
}

func TestMemberWechatDisabledAndRecoveryInvites(t *testing.T) {
	f := newWX(t)
	token := f.memberInvitation()
	key := f.core.wechat.identityKey("803")
	if _, state := f.core.bindWechatIdentity("803", hash(token)); state != "confirmed" {
		t.Fatal(state)
	}
	owner, _ := f.core.bindWechatIdentity("801", "")
	if owner == "" {
		t.Fatal("missing owner")
	}
	admin := fixture{t, f.core, f.panel, f.client}
	admin.authenticate(owner)
	f.callBody("PUT", "/api/account/members/"+key, map[string]bool{"disabled": true, "confirm": true}, 200, nil)
	if _, state := f.core.bindWechatIdentity("803", ""); state != "denied" {
		t.Fatal(state)
	}
	issue := func(name string) {
		if err := put(f.core.db, consoleInviteKind, name, consoleInvite{ID: name, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	issue("old")
	if _, state := f.core.bindWechatIdentity("803", "old"); state != "denied" {
		t.Fatal(state)
	}
	if err := f.core.beginRestore("invite"); err != nil {
		t.Fatal(err)
	}
	if _, err := load[consoleInvite](f.core.db, consoleInviteKind, "old"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if used, err := load[consoleInvite](f.core.db, consoleInviteKind, hash(token)); err != nil || used.UsedAt == nil {
		t.Fatal("lost used invite")
	}
	issue("new")
	if err := f.core.beginRestore("invite"); err != nil {
		t.Fatal(err)
	}
	if _, err := activeInvitation(f.core.db, "new"); err != nil {
		t.Fatal(err)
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
