package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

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
	after = managedSiteLine.ReplaceAllStringFunc(after, func(line string) string { return line + banGuard })
	conf := before + "\nhttp {\n" + strings.Replace(banHTTP, "@socket@", socket, 1) + after
	out := filepath.Join(dir, "openresty.conf")
	return out, atomicWrite(out, []byte(conf), 0600)
}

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
	dir := filepath.Join(r.Dir, "guard")
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "ban.sock"))
	}}
	client := &http.Client{Transport: tr, Timeout: 2 * time.Second, CheckRedirect: noRedirect}
	data := body.Bytes()
	res, err := client.Post("http://localhost/bans", "text/plain", &body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 204 {
		return fmt.Errorf("OpenResty 返回 %d", res.StatusCode)
	}
	return atomicWrite(filepath.Join(dir, "active"), data, 0600)
}
