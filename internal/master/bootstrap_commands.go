package master

import (
	_ "embed"
	"strings"
)

//go:embed bootstrap_linux.sh
var linuxBootstrap string

//go:embed bootstrap_windows.ps1
var windowsBootstrap string

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func makeLinuxBootstrap(origin, node, name, token, mode string) string {
	return strings.NewReplacer(
		"@MASTER@", shellQuote(origin), "@NODE@", shellQuote(node), "@NAME@", shellQuote(name),
		"@TOKEN@", shellQuote(token), "@MODE@", shellQuote(mode),
	).Replace(linuxBootstrap)
}

func makeLinuxQuickCommand(origin, token, mode string) string {
	scheme, _, _ := strings.Cut(origin, ":")
	return "(umask 077; f=$(mktemp) || exit; trap 'rm -f \"$f\"' EXIT; code=$(curl -fsS --proto " +
		shellQuote("="+scheme) + " --connect-timeout 12 --max-time 60 -H " +
		shellQuote("Authorization: Bearer "+token) + " " + shellQuote(origin+"/api/bootstrap/linux.sh?mode="+mode) +
		" -o \"$f\" -w '%{http_code}') && [ \"$code\" = 200 ] && bash \"$f\")"
}
func makeWindowsBootstrap(origin, node, token, mode string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return strings.NewReplacer(
		"@MASTER@", quote(origin), "@NODE@", quote(node), "@TOKEN@", quote(token), "@MODE@", quote(mode),
	).Replace(windowsBootstrap)
}
