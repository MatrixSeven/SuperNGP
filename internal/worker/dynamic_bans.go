package worker

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"super-ngp/internal/protocol"
)

// Install a separate runtime config so the native nginx.conf is always usable
// for rollback. The server-level check also covers return/redirect directives.
var managedSiteLine = regexp.MustCompile("(?m)^    set \\$ngp_site '[a-zA-Z0-9_-]+';$")

func (r *Runtime) testConfig(name string) error {
	path, err := r.runtimeConfig(name)
	if err != nil {
		return err
	}
	return r.invoke(path, "-t")
}

func (r *Runtime) runtimeConfig(name string) (string, error) {
	dir := filepath.Join(r.Dir, "revisions", name)
	path := filepath.Join(dir, "nginx.conf")
	if !r.dynamic() {
		return path, nil
	}
	livePath := filepath.Join(dir, "guard.conf")
	_, statErr := os.Stat(livePath)
	live := statErr == nil
	if live {
		path = livePath
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Join(r.Dir, "guard"), 0700); err != nil {
		return "", err
	}
	socket, err := nginxPath("unix:" + filepath.Join(r.Dir, "guard", "ban.sock"))
	if err != nil {
		return "", err
	}
	before, after, ok := strings.Cut(string(raw), "\nhttp {\n")
	if !ok {
		return "", errors.New("缺少受管 HTTP 配置")
	}
	if r.state.NginxUser == "" {
		before = r.openRestyDefaultUser() + before
	}
	httpConf := strings.Replace(banHTTP, "@socket@", socket, 1)
	// The EL9 arm64 build defaults to 32 bytes, too small for ordinary hostnames.
	if runtime.GOARCH == "arm64" && !strings.Contains(after, "server_names_hash_bucket_size") {
		httpConf = "  server_names_hash_bucket_size 128;\n" + httpConf
	}
	guard := banGuard
	if live {
		zone := "rules_" + strings.ReplaceAll(name, "-", "_")
		lua := strings.NewReplacer("@zone@", zone, "@name@", name).Replace(liveLua)
		httpConf = "  map $host $ngp_rev { default 0; }\n  lua_shared_dict " + zone + " 96m;\n" + strings.Replace(httpConf, "init_by_lua_block {", "init_by_lua_block {\n"+lua, 1)
		httpConf = strings.Replace(httpConf, "location = /bans {", rulesEndpoint+"\n    location = /bans {", 1)
		after = strings.Replace(after, `"revision":1,`, `"revision":$ngp_rev,`, 1)
		after = strings.ReplaceAll(after, `proxy_cache_key "1|`, `proxy_cache_key "$ngp_rev|`)
		after = strings.Replace(after, "return 200 '"+r.state.Instance+" 1';", "set_by_lua_block $ngp_probe { return ngx.shared."+zone+":get('rev') } return 200 '"+r.state.Instance+" $ngp_probe';", 1)
		guard = liveGuard + guard
	}
	after = managedSiteLine.ReplaceAllStringFunc(after, func(line string) string { return line + guard })
	conf := before + "\nhttp {\n" + httpConf + after
	out := filepath.Join(dir, "openresty.conf")
	return out, atomicWrite(out, []byte(conf), 0600)
}

const liveGuard = `
    set $ngp_rev 0;
    set $ngp_protection "";
    set $ngp_blocked_by "";
    set_by_lua_block $ngp_action { return package.loaded.ngp_check() }
    if ($ngp_action = 403) { return 403; }
    if ($ngp_action = 444) { return 444; }
`

const rulesEndpoint = `
    location = /rules {
      client_max_body_size 32m;
      client_body_buffer_size 32m;
      content_by_lua_block {
        if ngx.req.get_method() ~= "POST" then return ngx.exit(405) end
        ngx.req.read_body()
        package.loaded.ngp_publish(assert(ngx.req.get_body_data()))
        return ngx.exit(204)
      }
    }`

const banHTTP = `
  lua_shared_dict ngp_bans 2m;
  init_by_lua_block {
    local dict = ngx.shared.ngp_bans
    local function update(data)
      local keep = {}
      for expires, key, value in data:gmatch("(%d+) (%S+) (%S+)") do
        local ttl = tonumber(expires) - ngx.time()
        if ttl > 0 then
          assert(dict:safe_set(key, value, ttl))
          keep[key] = true
        end
      end
      for _, key in ipairs(dict:get_keys(0)) do
        if not keep[key] then dict:delete(key) end
      end
    end
    package.loaded.ngp_update = update
    local file = io.open(ngx.config.prefix() .. "guard/active", "r")
    if file then
      local data = file:read("*a")
      file:close()
      update(data)
    end
  }
  server {
    listen @socket@;
    server_name localhost;
    access_log off;
    client_max_body_size 1m;
    client_body_buffer_size 1m;
    location = /bans {
      content_by_lua_block {
        if ngx.req.get_method() ~= "POST" then return ngx.exit(405) end
        ngx.req.read_body()
        local data = ngx.req.get_body_data()
        if not data then return ngx.exit(400) end
        package.loaded.ngp_update(data)
        return ngx.exit(204)
      }
    }
    location / { return 404; }
  }
`

const banGuard = `
    set_by_lua_block $ngp_ban {
      local dict = ngx.shared.ngp_bans
      local ip = ngx.var.remote_addr
      local site = ngx.var.ngp_site .. "/" .. ngx.var.host
      local id = dict:get(ip) or dict:get(site .. "/" .. ip)
      if not id or dict:get("!" .. site) then return "" end
      if ngx.var.scheme == "http" and dict:get("!" .. site .. ngx.var.uri) then return "" end
      return id
    }
    if ($ngp_ban) { set $ngp_blocked_by $ngp_ban; return 403; }
`

func (r *Runtime) syncBans(b *protocol.DynamicBans) error {
	if !r.dynamic() {
		return errors.New("当前运行程序不支持动态封禁")
	}
	var body bytes.Buffer
	body.WriteByte('\n')
	var latest int64
	for _, rule := range b.Rules {
		ip, err := netip.ParsePrefix(rule.CIDR)
		if err != nil || ip.Bits() != ip.Addr().BitLen() || !identifier.MatchString(rule.ID) {
			return errors.New("无效的临时封禁")
		}
		key := ip.Addr().String()
		if rule.Domain != "" {
			if !identifier.MatchString(rule.SiteID) || !validDomain(rule.Domain) {
				return errors.New("无效的封禁域名")
			}
			key = rule.SiteID + "/" + rule.Domain + "/" + key
		}
		latest = max(latest, rule.Until)
		fmt.Fprintf(&body, "%d %s r_%s\n", rule.Until, key, rule.ID)
	}
	for _, key := range b.Exempt {
		if strings.ContainsAny(key, " \t\r\n") {
			return errors.New("无效的豁免域名")
		}
		fmt.Fprintf(&body, "%d !%s exempt\n", latest, key)
	}
	data := body.Bytes()
	if err := r.postGuard("/bans", &body); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(r.Dir, "guard", "active"), data, 0600)
}

func (r *Runtime) postGuard(path string, body io.Reader) error {
	client := guardClient(filepath.Join(r.Dir, "guard", "ban.sock"))
	res, err := client.Post("http://localhost"+path, "application/octet-stream", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 204 {
		return fmt.Errorf("OpenResty 返回 %d", res.StatusCode)
	}
	return nil
}
