package master

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGeoIPDownloadURL(t *testing.T) {
	u, err := geoIPDownloadURL(geoIPSettings{SourceURL: geoIPGitHubURL, ProxyPrefix: "https://mirror.example/download"})
	if err != nil || u.String() != "https://mirror.example/download/"+geoIPGitHubURL {
		t.Fatalf("unexpected accelerator URL: %v, %v", u, err)
	}
	for _, address := range []string{"http://example.com/city.mmdb", "https://127.0.0.1/", "https://[::1]/", "https://user@example.com/city.mmdb"} {
		if _, err := geoIPHTTPS(address); err == nil {
			t.Errorf("invalid source accepted: %s", address)
		}
	}
	for _, address := range []string{"100.64.1.1", "169.254.169.254", "fd00::1", "203.0.113.12"} {
		if publicGeoIP(netip.MustParseAddr(address)) {
			t.Errorf("reserved address treated as public: %s", address)
		}
	}
}

func TestGeoIPUpdateRejectsInvalidDatabase(t *testing.T) {
	f := newFixture(t)
	var status geoIPStatus
	f.call("GET", "/api/geoip", nil, 200, "", &status)
	if status.SourceURL != "" || status.DefaultURL != geoIPDefaultURL(time.Now()) || status.Phase != "idle" || status.Dataset != nil {
		t.Fatalf("unexpected initial status: %+v", status)
	}
	f.call("POST", "/api/geoip/update", geoIPSettings{SourceURL: "https://127.0.0.1/city.mmdb"}, 400, "", nil)
	stage := filepath.Join(t.TempDir(), "invalid.mmdb")
	if err := os.WriteFile(stage, []byte("invalid dataset"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.core.installGeoIP(stage); err == nil {
		t.Fatal("invalid dataset installed")
	}
	if _, err := os.Stat(f.core.geoIPPath()); !os.IsNotExist(err) {
		t.Fatalf("invalid dataset left in live storage: %v", err)
	}
}
