package master

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestInitialPassword(t *testing.T) {
	var initial passwordInput
	prints := 0
	opts := Options{DataDir: t.TempDir(), Username: "My.Admin", OnInitialPassword: func(name, password string) {
		prints++
		initial = passwordInput{Username: name, Password: password}
	}}
	start := func() *fixture {
		t.Helper()
		s, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		h := httptest.NewServer(s)
		jar, _ := cookiejar.New(nil)
		return &fixture{t, s, h, &http.Client{Jar: jar}}
	}
	f := start()
	defer func() { f.server.Close(); f.core.Close() }()
	if prints != 1 || initial.Username != "my.admin" || len(initial.Password) < 12 {
		t.Fatal("expected a single initial administrator credential")
	}
	f.call("POST", "/api/login", initial, 200, "", nil)
	f.call("GET", "/api/session", nil, 200, "", nil)
	changed := passwordInput{Username: initial.Username, Password: secret(18)}
	f.call("PUT", "/api/account/password", changed, 200, "", nil)
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": false}, 200, "", nil)
	f.server.Close()
	f.core.Close()

	opts.Username = "other"
	f = start()
	if prints != 1 {
		t.Fatal("restart printed a new password")
	}
	f.call("POST", "/api/login", changed, 403, "", nil)
	f.authenticate()
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": true}, 200, "", nil)
	f.call("POST", "/api/logout", nil, 200, "", nil)
	f.call("POST", "/api/login", initial, 401, "", nil)
	f.call("POST", "/api/login", changed, 200, "", nil)
}

func TestResetPassword(t *testing.T) {
	dir := t.TempDir()
	if _, password, err := ResetPassword(dir); err == nil || password != "" {
		t.Fatal("reset must require an initialized database")
	}
	f := fixtureAt(t, dir)
	name, first, err := ResetPassword(dir)
	if err != nil || name != "admin" || len(first) != 24 {
		t.Fatalf("reset for an installation without a password: %v", err)
	}
	f.call("GET", "/api/session", nil, 401, "", nil)
	f.call("POST", "/api/login", passwordInput{Username: name, Password: first}, 200, "", nil)
	old := passwordInput{Username: "custom-admin", Password: secret(18)}
	f.call("PUT", "/api/account/password", old, 200, "", nil)
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": false}, 200, "", nil)

	name, next, err := ResetPassword(dir)
	if err != nil || name != old.Username || next == first {
		t.Fatalf("reset should retain the login name and generate a new password: %v", err)
	}
	f.call("GET", "/api/session", nil, 401, "", nil)
	f.call("POST", "/api/login", old, 401, "", nil)
	f.call("POST", "/api/login", passwordInput{Username: name, Password: next}, 200, "", nil)
}

func TestPasswordLoginOptIn(t *testing.T) {
	f := newFixture(t)
	visitor := *f
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	visitor.client = &http.Client{Jar: jar}
	credentials := passwordInput{Username: " Test.Admin ", Password: "different-test-password"}
	var state map[string]bool
	var fault map[string]string
	visitor.call("GET", "/api/auth/password", nil, 200, "", &state)
	if state["enabled"] {
		t.Fatal("password login should start disabled")
	}
	visitor.call("POST", "/api/login", credentials, 403, "", &fault)
	if fault["error"] != passwordDisabledText {
		t.Fatalf("unexpected disabled message: %q", fault["error"])
	}
	visitor.call("PUT", "/api/system/password-login", map[string]bool{"enabled": true}, 401, "", nil)
	visitor.call("PUT", "/api/account/password", credentials, 401, "", nil)
	f.call("PUT", "/api/system/password-login", map[string]bool{}, 400, "", nil)

	f.call("PUT", "/api/account/password", credentials, 200, "", nil)

	legacy := passwordInput{Username: "admin", Password: "old-console-password"}
	legacyHash, err := bcrypt.GenerateFromPassword([]byte(legacy.Password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := put(f.core.db, "system", "admin", administrator{Username: legacy.Username, Hash: legacyHash}); err != nil {
		t.Fatal(err)
	}
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": true}, 200, "", nil)
	visitor.call("GET", "/api/auth/password", nil, 200, "", &state)
	if !state["enabled"] {
		t.Fatal("public status did not reflect policy update")
	}
	visitor.call("POST", "/api/login", legacy, 401, "", nil)
	if err := put(f.core.db, passwordKind, legacy.Username, passwordCredential{UserID: "other", Hash: legacyHash}); err != nil {
		t.Fatal(err)
	}
	visitor.call("POST", "/api/login", legacy, 401, "", nil)
	visitor.call("POST", "/api/login", passwordInput{Username: "test.admin", Password: "incorrect-password"}, 401, "", nil)
	visitor.call("POST", "/api/login", credentials, 200, "", nil)
	var session map[string]string
	visitor.call("GET", "/api/session", nil, 200, "", &session)
	if session["username"] != "admin" {
		t.Fatalf("password login used the wrong account: %v", session)
	}
	body := visitor.call("GET", "/api/account/password", nil, 200, "", nil)
	if strings.TrimSpace(string(body)) != `{"enabled":true,"username":"test.admin"}` {
		t.Fatalf("unexpected credential metadata: %s", body)
	}
	stored, err := load[passwordCredential](f.core.db, passwordKind, "test.admin")
	if err != nil || strings.Contains(string(stored.Hash), credentials.Password) ||
		bcrypt.CompareHashAndPassword(stored.Hash, []byte(credentials.Password)) != nil {
		t.Fatalf("credential was not stored as a usable hash: %v", err)
	}

	renamed := passwordInput{Username: "renamed-admin", Password: "another-test-password"}
	visitor.call("PUT", "/api/account/password", renamed, 200, "", nil)
	visitor.call("POST", "/api/logout", nil, 200, "", nil)
	visitor.call("POST", "/api/login", credentials, 401, "", nil)
	visitor.call("POST", "/api/login", renamed, 200, "", nil)
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": false}, 200, "", nil)
	visitor.call("GET", "/api/session", nil, 200, "", nil)
	visitor.call("POST", "/api/logout", nil, 200, "", nil)
	visitor.call("POST", "/api/login", renamed, 403, "", &fault)
	if fault["error"] != passwordDisabledText {
		t.Fatalf("unexpected disabled message after toggling off: %q", fault["error"])
	}
}
