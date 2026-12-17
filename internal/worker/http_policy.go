package worker

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

const hstsHeader = `add_header Strict-Transport-Security "max-age=31536000; includeSubDomains; preload" always;`

type routePolicy struct {
	revisionDir string
	hsts, tls   bool
	revision    int64
	access      *protocol.IPAccess
}

func writeHTTPStorage(b *strings.Builder, s protocol.Snapshot, local localConfig, instance string) {
	cache, externalTemp := false, false
	for _, site := range s.Sites {
		if site.Enabled {
			externalTemp = externalTemp || site.MaxBodyMiB == -1 || site.LocalIngress != "" || site.ManagedIngress != nil
			cache = cache || slices.ContainsFunc(site.Routes, func(r protocol.Route) bool { return r.CacheStatic })
		}
	}
	// A root-launched Nginx drops privileges for its workers. It creates and
	// chowns these directories itself, outside the 0700 enrollment/PEM tree.
	prefix := "temp/"
	if local.OS == "linux" && os.Geteuid() == 0 && (cache || externalTemp) {
		prefix = "/var/cache/super-ngp-" + instance + "-"
	}
	fmt.Fprintf(b, "  client_body_temp_path %sclient;\n  proxy_temp_path %sproxy;\n", prefix, prefix)
	b.WriteString("  fastcgi_temp_path temp/fastcgi;\n  uwsgi_temp_path temp/uwsgi;\n  scgi_temp_path temp/scgi;\n")
	if !cache {
		return
	}
	fmt.Fprintf(b, "  proxy_cache_path %sassets levels=1:2 keys_zone=ngp_assets:4m max_size=256m inactive=60m use_temp_path=off;\n", prefix)
	b.WriteString(`  map $uri $ngp_not_asset {
    default 1;
    ~*\.(css|js|jpe?g|gif|png|webp|avif|woff2?|eot|ttf|svg|ico|css\.map|js\.map)$ 0;
  }
  map "$http_authorization$http_cookie$http_upgrade$http_pragma$http_cache_control$http_if_range$http_if_match$http_if_none_match$http_if_modified_since$http_if_unmodified_since$http_transfer_encoding" $ngp_private_request { "" 0; default 1; }
  map $http_connection $ngp_upgrade_request { default 0; ~*upgrade 1; }
  map $http_content_length $ngp_body_request { "" 0; "0" 0; default 1; }
  map $http_range $ngp_skip_range { "" 0; ~^bytes=([0-9]+-[0-9]*|-[0-9]+)$ 0; default 1; }
  map $upstream_status $ngp_skip_status { default 1; 200 0; 301 0; 302 0; }
`)
}

func writeAssetCacheLocation(b *strings.Builder, revision int64) {
	// Preserve a real HEAD upstream and isolate it from GET. Only validated
	// single ranges can be cached, before the final unrestricted URI in the key.
	fmt.Fprintf(b, `      proxy_cache ngp_assets;
      proxy_cache_key "%d|$scheme|$host|$server_port|$request_method|$http_range|$request_uri";
      proxy_cache_methods GET HEAD;
      proxy_cache_convert_head off;
      proxy_set_header Range $http_range;
      proxy_set_header If-Range $http_if_range;
      proxy_set_header If-Match $http_if_match;
      proxy_set_header If-None-Match $http_if_none_match;
      proxy_set_header If-Modified-Since $http_if_modified_since;
      proxy_set_header If-Unmodified-Since $http_if_unmodified_since;
      proxy_cache_bypass $ngp_not_asset $ngp_private_request $ngp_upgrade_request $ngp_body_request $ngp_skip_range;
      proxy_no_cache $ngp_not_asset $ngp_private_request $ngp_upgrade_request $ngp_body_request $ngp_skip_range $ngp_skip_status;
      proxy_cache_valid 200 302 10m;
      proxy_cache_valid 301 1h;
      proxy_cache_lock on;
`, revision)
}
