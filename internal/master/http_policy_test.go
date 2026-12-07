package master

import (
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestHTTPPolicyCapability(t *testing.T) {
	old := Node{Name: "legacy", OS: "linux"}
	newNode := old
	newNode.Capabilities = []string{protocol.HTTPPolicyCapability}
	for _, site := range []protocol.Site{{HSTS: true}, {MaxBodyMiB: -1}, {RedirectHTTPS: true, RedirectHTTPSStatus: 301}, {Routes: []protocol.Route{{CacheStatic: true}}}} {
		site.Enabled = true
		s := protocol.Snapshot{Sites: []protocol.Site{site}}
		if e := checkCapabilities(old, s); e == nil || !strings.Contains(e.Error(), protocol.HTTPPolicyCapability) {
			t.Fatal("old worker accepted", site, e)
		}
		if e := checkCapabilities(newNode, s); e != nil {
			t.Fatal(e)
		}
	}
	for _, status := range []int{0, 308} {
		if e := checkCapabilities(old, protocol.Snapshot{Sites: []protocol.Site{{Enabled: true, RedirectHTTPS: true, RedirectHTTPSStatus: status, MaxBodyMiB: 1}}}); e != nil {
			t.Fatal(e)
		}
	}
}
