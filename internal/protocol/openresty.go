package protocol

import "strings"

const (
	OpenRestyUpgradeCapability = "openresty-runtime"
	DynamicBanCapability       = "openresty-bans"
)

func NginxRuntimeVersion(version string) string {
	if v, ok := strings.CutPrefix(version, "openresty-"); ok {
		return "openresty/" + v
	}
	return "nginx/" + version
}

// Only temporary single-address bans travel on this channel.
type DynamicBan struct {
	BlockedSource
	Until int64 `json:"until"`
}
type DynamicBans struct {
	Tag    string       `json:"tag"`
	Rules  []DynamicBan `json:"rules,omitempty"`
	Exempt []string     `json:"exempt,omitempty"`
}
