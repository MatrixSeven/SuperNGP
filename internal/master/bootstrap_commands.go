package master

import (
	_ "embed"
	"strings"
)

//go:embed bootstrap_linux.sh
var linuxBootstrap string

//go:embed bootstrap_windows.ps1
var windowsBootstrap string

func makeLinuxBootstrap(origin, node, token, mode string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	return strings.NewReplacer(
		"@MASTER@", quote(origin), "@NODE@", quote(node), "@TOKEN@", quote(token), "@MODE@", quote(mode),
	).Replace(linuxBootstrap)
}

func makeWindowsBootstrap(origin, node, token, mode string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return strings.NewReplacer(
		"@MASTER@", quote(origin), "@NODE@", quote(node), "@TOKEN@", quote(token), "@MODE@", quote(mode),
	).Replace(windowsBootstrap)
}
