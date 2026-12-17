package master

import (
	"errors"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"super-ngp/internal/protocol"
)

const geoIPGitHubURL = "https://raw.githubusercontent.com/P3TERX/GeoLite.mmdb/download/GeoLite2-City.mmdb"
const geoIPMaxBytes = 192 << 20

func geoIPDefaultURL(now time.Time) string {
	return "https://download.db-ip.com/free/dbip-city-lite-" + now.Format("2006-01") + ".mmdb.gz"
}

type geoIPSettings struct {
	SourceURL   string `json:"sourceUrl"`
	ProxyPrefix string `json:"proxyPrefix"`
}

type geoIPDataset struct {
	Type      string    `json:"type"`
	BuiltAt   time.Time `json:"builtAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Size      int64     `json:"size"`
}

type geoIPStatus struct {
	geoIPSettings
	DefaultURL string        `json:"defaultUrl"`
	GitHubURL  string        `json:"gitHubUrl"`
	Dataset    *geoIPDataset `json:"dataset,omitempty"`
	Phase      string        `json:"phase"`
	Downloaded int64         `json:"downloaded"`
	Total      int64         `json:"total"`
	Error      string        `json:"error,omitempty"`
}

type geoIPStore struct {
	mu     sync.RWMutex
	reader *maxminddb.Reader
	status geoIPStatus
}

func (s *Server) geoIPPath() string { return filepath.Join(s.opts.DataDir, "geoip.mmdb") }

func (s *Server) loadGeoIP() {
	g := &s.geoIP
	g.status = geoIPStatus{GitHubURL: geoIPGitHubURL, Phase: "idle"}
	if settings, err := load[geoIPSettings](s.db, "system", "geoip-source"); err == nil {
		g.status.geoIPSettings = settings
	}
	reader, info, err := openGeoIP(s.geoIPPath())
	if err == nil {
		g.reader, g.status.Dataset = reader, info
	} else if !errors.Is(err, os.ErrNotExist) {
		g.status.Error = "已保存的地理位置库无法读取，请重新下载。"
		log.Printf("GeoIP database: %v", err)
	}
}

func (g *geoIPStore) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reader != nil {
		_ = g.reader.Close()
		g.reader = nil
	}
}

func (s *Server) geoIPRoutes() {
	s.route("GET /api/geoip", true, func(http.ResponseWriter, *http.Request) (any, error) {
		s.geoIP.mu.RLock()
		defer s.geoIP.mu.RUnlock()
		return s.geoIP.view(), nil
	})
	s.route("POST /api/geoip/update", true, s.startGeoIPUpdate)
}

func (g *geoIPStore) view() geoIPStatus {
	result := g.status
	result.DefaultURL = geoIPDefaultURL(time.Now())
	return result
}

func (s *Server) startGeoIPUpdate(_ http.ResponseWriter, r *http.Request) (any, error) {
	var settings geoIPSettings
	if err := read(r, &settings); err != nil {
		return nil, err
	}
	settings.SourceURL = strings.TrimSpace(settings.SourceURL)
	settings.ProxyPrefix = strings.TrimRight(strings.TrimSpace(settings.ProxyPrefix), "/")
	resolved := settings
	if resolved.SourceURL == "" {
		resolved.SourceURL = geoIPDefaultURL(time.Now())
	}
	if _, err := geoIPDownloadURL(resolved); err != nil {
		return nil, problem(400, "%s", err)
	}
	g := &s.geoIP
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.status.Phase != "idle" {
		return nil, problem(409, "地理位置库正在更新")
	}
	if s.ctx.Err() != nil {
		return nil, problem(503, "Master 正在关闭")
	}
	if err := put(s.db, "system", "geoip-source", settings); err != nil {
		return nil, err
	}
	g.status.geoIPSettings = settings
	g.status.Phase, g.status.Error = "downloading", ""
	g.status.Downloaded, g.status.Total = 0, 0
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		err := s.updateGeoIP(resolved)
		if err == nil {
			s.updateNetworkLists(true)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		g.status.Phase = "idle"
		if err != nil {
			g.status.Error = err.Error()
		}
	}()
	return g.view(), nil
}

func (g *geoIPStore) locate(entries []protocol.LogEntry) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.reader == nil {
		return
	}
	cache := make(map[string]string)
	source := geoIPProvider(g.reader.Metadata.DatabaseType)
	for i := range entries {
		entry := &entries[i]
		if entry.Client == "" {
			continue
		}
		place, ok := cache[entry.Client]
		if !ok {
			place = geoIPLocation(g.reader, entry.Client)
			cache[entry.Client] = place
		}
		entry.Location = place
		if place != "" && place != "内网或保留地址" {
			entry.LocationSource = source
		}
	}
}

func geoIPProvider(kind string) string {
	kind = strings.ToLower(kind)
	switch {
	case strings.HasPrefix(kind, "dbip"):
		return "db-ip"
	case strings.HasPrefix(kind, "geolite2"), strings.HasPrefix(kind, "geoip2"):
		return "maxmind"
	default:
		return ""
	}
}

type geoIPNames struct {
	Names struct {
		Chinese string `maxminddb:"zh-CN"`
		English string `maxminddb:"en"`
	} `maxminddb:"names"`
}

func (n geoIPNames) name() string {
	if n.Names.Chinese != "" {
		return n.Names.Chinese
	}
	return n.Names.English
}

func geoIPLocation(db *maxminddb.Reader, client string) string {
	ip, err := netip.ParseAddr(client)
	if err != nil || ip.Zone() != "" {
		return ""
	}
	ip = ip.Unmap()
	if !publicGeoIP(ip) {
		return "内网或保留地址"
	}
	var record struct {
		Country      geoIPNames   `maxminddb:"country"`
		Subdivisions []geoIPNames `maxminddb:"subdivisions"`
		City         geoIPNames   `maxminddb:"city"`
	}
	result := db.Lookup(ip)
	if !result.Found() || result.Decode(&record) != nil {
		return ""
	}
	var names []string
	for _, place := range append([]geoIPNames{record.Country}, append(record.Subdivisions, record.City)...) {
		if name := place.name(); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, " · ")
}
