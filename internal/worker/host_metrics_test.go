package worker

import (
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestAccessMetricsSeparateActualHosts(t *testing.T) {
	log := strings.Join([]string{
		`{"siteId":"one","host":"first.test","authority":"First.Test:8443","status":200}`,
		`{"siteId":"one","host":"first.test","authority":"first.test.","status":404}`,
		`{"siteId":"one","host":"first.test","authority":"second.test","status":503}`,
		`{"siteId":"one","host":"first.test","authority":"","status":400}`,
		`{"siteId":"two","host":"first.test","status":200}`,
	}, "\n") + "\n"
	cursor := fileCursor{}
	sites := make(map[string]*protocol.SiteMetrics)
	hosts := make(map[protocol.HostKey]protocol.HostMetrics)
	if err := countLogLines(strings.NewReader(log), &cursor, sites, hosts, make(map[string]int64), nil); err != nil {
		t.Fatal(err)
	}
	first := hosts[protocol.HostKey{SiteID: "one", Host: "first.test"}]
	second := hosts[protocol.HostKey{SiteID: "one", Host: "second.test"}]
	if len(hosts) != 3 || first.Requests != 2 || first.Errors4xx != 1 || second.Requests != 1 || second.Errors5xx != 1 {
		t.Fatalf("unexpected per-Host metrics: %+v", hosts)
	}
	if sites["one"].Requests != 4 || sites["one"].Errors4xx != 2 || sites["two"].Requests != 1 {
		t.Fatalf("service totals changed: %+v", sites)
	}
	a := protocol.Metrics{Time: time.Now(), Hosts: []protocol.HostMetrics{first}}
	b := protocol.Metrics{Time: a.Time.Add(time.Second), Hosts: []protocol.HostMetrics{second}}
	c, ok := mergeMetrics(a, b)
	if !ok || len(c.Hosts) != 2 || c.Hosts[0] != first || c.Hosts[1] != second {
		t.Fatalf("backlog merge lost original Hosts: %+v", c.Hosts)
	}
}
