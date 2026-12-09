package master

import (
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestChangePasswordAndLogoutOthers(t *testing.T) {
	f := newFixture(t)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	other := *f
	other.client = &http.Client{Jar: jar}
	oldLogin := map[string]string{"username": "admin", "password": "test-only-password"}
	other.call("POST", "/api/login", oldLogin, 200, "", nil)
	f.call("PUT", "/api/account/password", map[string]string{
		"currentPassword": "incorrect-password", "newPassword": "a-replacement-password",
	}, 400, "", nil)
	other.call("GET", "/api/session", nil, 200, "", nil)
	f.call("PUT", "/api/account/password", map[string]string{
		"currentPassword": oldLogin["password"], "newPassword": "a-replacement-password",
	}, 200, "", nil)
	other.call("GET", "/api/session", nil, 401, "", nil)
	f.call("GET", "/api/session", nil, 200, "", nil)
	other.call("POST", "/api/login", oldLogin, 401, "", nil)
	other.call("POST", "/api/login", map[string]string{"username": "admin", "password": "a-replacement-password"}, 200, "", nil)
	f.call("POST", "/api/account/logout-others", nil, 200, "", nil)
	other.call("GET", "/api/session", nil, 401, "", nil)
	f.call("GET", "/api/session", nil, 200, "", nil)
}
