package master

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestAboutKeepsBuildInfoWhenDataUsageIsUnavailable(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "missing")
	s := &Server{opts: Options{DataDir: dataDir, Version: "test-version"}}
	result, err := s.systemAbout(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/system/about", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var about map[string]any
	if err := json.Unmarshal(body, &about); err != nil {
		t.Fatal(err)
	}
	if about["version"] != "test-version" || about["platform"] == "" || about["goVersion"] == "" || about["dataBytes"] != nil {
		t.Fatalf("unexpected about info: %s", body)
	}
}

func TestAboutCountsReadableFilesBesideUnreadableDirectory(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "visible"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dataDir, "archive")
	if err := os.Mkdir(archive, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(archive, 0700) })
	if _, err := os.ReadDir(archive); !errors.Is(err, fs.ErrPermission) {
		t.Skip("test process can read an inaccessible directory")
	}
	s := &Server{opts: Options{DataDir: dataDir, Version: "test-version"}}
	result, err := s.systemAbout(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/system/about", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var about struct {
		Version          string `json:"version"`
		DataBytes        int64  `json:"dataBytes"`
		DataUsagePartial bool   `json:"dataUsagePartial"`
	}
	if err := json.Unmarshal(body, &about); err != nil {
		t.Fatal(err)
	}
	if about.Version != "test-version" || about.DataBytes != 4 || !about.DataUsagePartial {
		t.Fatalf("unexpected about info: %s", body)
	}
}
