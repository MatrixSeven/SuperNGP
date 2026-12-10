package master

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestConsoleIPPolicyProtectsAdminAndLogin(t *testing.T) {
	f := newFixture(t)
	f.call("PUT", "/api/console-access", map[string]any{"allowlist": []string{"192.0.2.0/24"}}, 400, "", nil)
	f.call("PUT", "/api/console-access", map[string]any{"allowlist": []string{"127.0.0.1"}}, 200, "", nil)
	base, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, unix bool, real string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, f.server.URL+path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.1:1025"
		if unix {
			r.RemoteAddr = "@"
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.UnixAddr{Name: "/test.sock", Net: "unix"}))
		}
		r.Header.Set("X-Real-IP", real)
		for _, cookie := range f.client.Jar.Cookies(base) {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		f.core.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, expected %d: %s", method, path, w.Code, want, w.Body.String())
		}
	}
	request("GET", "/api/session", "", false, "127.0.0.1", 403)
	f.call("PUT", "/api/system/password-login", map[string]bool{"enabled": true}, 200, "", nil)
	login := `{"username":"test-user","password":"test-password"}`
	request("POST", "/api/login", login, false, "127.0.0.1", 403)
	request("POST", "/api/login", login, true, "127.0.0.1", 401)
	request("POST", "/api/login", login, true, "192.0.2.1", 403)
	request("GET", "/api/auth/wechat", "", false, "127.0.0.1", 403)
	request("GET", "/api/session", "", true, "127.0.0.1", 200)
	request("GET", "/api/session", "", true, "192.0.2.1", 403)
	request("GET", "/healthz", "", false, "", 200)
	// A Worker joining from a different IP still follows the bootstrap path.
	request("POST", "/api/worker/join", "invalid-json", false, "", 400)
	f.call("PUT", "/api/console-access", map[string]any{"allowlist": []string{}}, 200, "", nil)
	request("GET", "/api/session", "", false, "", 200)
}
