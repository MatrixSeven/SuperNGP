package master

import (
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestPasswordDisabledAndLogoutOwnOtherSessions(t *testing.T) {
	f := newFixture(t)
	newBrowser := func(member string) fixture {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		other := *f
		other.client = &http.Client{Jar: jar}
		other.authenticate(member)
		return other
	}
	invited := consoleUser{ID: "invited", Name: "邀请成员", Invited: true}
	if err := put(f.core.db, consoleUserKind, invited.ID, invited); err != nil {
		t.Fatal(err)
	}
	other, member := newBrowser(legacyConsoleUser), newBrowser(invited.ID)
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "legacy"}, 404, "", nil)
	f.call("PUT", "/api/account/password", map[string]string{}, 404, "", nil)
	f.call("POST", "/api/account/logout-others", nil, 200, "", nil)
	f.call("GET", "/api/session", nil, 200, "", nil)
	other.call("GET", "/api/session", nil, 401, "", nil)
	member.call("GET", "/api/session", nil, 200, "", nil)
	member.call("GET", "/api/nodes", nil, 200, "", nil)
}
