-- Loaded once per configuration. Workers only decode on revision changes.
local json = require "cjson"
local store = ngx.shared["@zone@"]
local current, blob, offset
local function decode(data)
    local sep = assert(data:find("\n", 1, true))
    local rules = json.decode(data:sub(1, sep - 1))
    assert(rules.Revision and rules.Sites and rules.Sets)
    for _, site in pairs(rules.Sites) do
        for _, rule in ipairs(site.Blocks or {}) do
            if rule.field ~= "path" then rule.value = rule.value:lower() end
            if rule.field == "header" then
                rule.var = "http_" .. rule.header:lower():gsub("-", "_")
            end
        end
    end
    return rules, sep
end

local function publish(data)
    local rules, sep = decode(data)
    local old = store:get("rev")
    local key = "data" .. rules.Revision
    assert(store:safe_set(key, data))
    assert(store:safe_set("rev", rules.Revision))
    current, blob, offset = rules, data, sep
    if old and old ~= rules.Revision then store:delete("data" .. old) end
end
local file = assert(io.open(ngx.config.prefix() .. "revisions/@name@/rules.bin", "rb"))
publish(file:read("*a"))
file:close()
package.loaded.ngp_publish = publish

local function refresh()
    local rev = store:get("rev")
    if current.Revision == rev then return end
    local data = store:get("data" .. rev)
    if not data then data = assert(store:get("data" .. store:get("rev"))) end
    current, offset = decode(data)
    blob = data
end

local function lookup(key, ip)
    local t = current.Sets[key]
    if not t then return end
    local n = #ip
    local idx = n == 4 and t.V4 or t.V6
    local stride = 2 * n + (t.IDs and 4 or 0)
    local left, right = 0, idx[2] - 1
    while left <= right do
        local mid = math.floor((left + right) / 2)
        local pos = offset + idx[1] + mid * stride
        if ip < blob:sub(pos + 1, pos + n) then
            right = mid - 1
        elseif ip > blob:sub(pos + n + 1, pos + 2*n) then
            left = mid + 1
        elseif t.IDs then
            local a,b,c,d = blob:byte(pos + 2*n + 1, pos + 2*n + 4)
            return t.IDs[((a*256+b)*256+c)*256+d]
        else
            return not t.Invert
        end
    end
    return t.Invert
end

local function matches(rule, path)
    local v = path
    if rule.field ~= "path" then v = (ngx.var[rule.var or "http_user_agent"] or ""):lower() end
    if rule.match == "equals" then return v == rule.value end
    local at = v:find(rule.value, 1, true)
    return at and (rule.match == "contains" or at == 1)
end

package.loaded.ngp_check = function()
    refresh()
    ngx.var.ngp_rev = tostring(current.Revision)
    local site, host, uri = ngx.var.ngp_site, ngx.var.host, ngx.var.uri
    local s = current.Sites[site]
    if not s then return 403 end
    if ngx.var.scheme == "http" and current.ACME[host .. uri] then return 0 end
    local ip = ngx.var.binary_remote_addr
    if #ip == 16 and ip:sub(1,12) == string.rep("\0",10).."\255\255" then ip = ip:sub(13) end
    if not current.Exempt[site .. "/" .. host] then
        local id = lookup("/", ip) or lookup(site .. "/" .. host, ip)
        if current.Wild and not id then
            for _ in host:gmatch("%.") do
                if id then break end
                host = host:sub(host:find(".", 1, true) + 1)
                id = lookup(site .. "/*." .. host, ip)
            end
        end
        if id then ngx.var.ngp_blocked_by = id; return 403 end
    end
    local access = s.Access
    if s.Routes and not (s.Redirect and ngx.var.scheme == "http") then
        for _, r in ipairs(s.Routes) do
            if uri == r.Path or (not r.Exact and uri:sub(1,#r.Path) == r.Path) then
                access = r.Policy
                break
            end
        end
    end
    if access and access ~= "" and lookup(access, ip) then return 403 end
    if s.Lists then
        for i, ref in ipairs(s.Lists) do
            if lookup(ref.digest, ip) then
                ngx.var.ngp_protection = "list_" .. i
                return ref.drop and 444 or 403
            end
        end
    end
    if s.Blocks then
        for i, rule in ipairs(s.Blocks) do
            if matches(rule, uri) then
                ngx.var.ngp_protection = rule.field .. "_" .. i
                return 403
            end
        end
    end
    return 0
end
