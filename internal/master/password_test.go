package master

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestPasswordLoginOptIn(t *testing.T) {
	f := newFixture(t)
	visitor := *f
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	visitor.client = &http.Client{Jar: jar}
	credentials := passwordInput{Username: " Test.Member ", Password: "different-test-password"}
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

	member := consoleUser{ID: "test-member", Name: "测试成员", Invited: true}
	if err := put(f.core.db, consoleUserKind, member.ID, member); err != nil {
		t.Fatal(err)
	}
	visitor.authenticate(member.ID)
	visitor.call("PUT", "/api/account/password", credentials, 200, "", nil)
	f.call("PUT", "/api/account/password", credentials, 409, "", nil)
	visitor.call("POST", "/api/logout", nil, 200, "", nil)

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
	visitor.call("POST", "/api/login", passwordInput{Username: "test.member", Password: "incorrect-password"}, 401, "", nil)
	visitor.call("POST", "/api/login", credentials, 200, "", nil)
	var session map[string]string
	visitor.call("GET", "/api/session", nil, 200, "", &session)
	if session["username"] != member.Name {
		t.Fatalf("password login used the wrong member: %v", session)
	}
	body := visitor.call("GET", "/api/account/password", nil, 200, "", nil)
	if strings.TrimSpace(string(body)) != `{"enabled":true,"username":"test.member"}` {
		t.Fatalf("unexpected credential metadata: %s", body)
	}
	stored, err := load[passwordCredential](f.core.db, passwordKind, "test.member")
	if err != nil || strings.Contains(string(stored.Hash), credentials.Password) ||
		bcrypt.CompareHashAndPassword(stored.Hash, []byte(credentials.Password)) != nil {
		t.Fatalf("credential was not stored as a usable hash: %v", err)
	}

	renamed := passwordInput{Username: "renamed-member", Password: "another-test-password"}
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
