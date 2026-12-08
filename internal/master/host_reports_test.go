package master

import (
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestHostReportsSeparateAliasesAndMatchWildcards(t *testing.T) {
	f := newFixture(t)
	worker := f.joined("edge-host")
	site := f.site(worker.NodeID, "host-traffic", 8094)
	site.Domains = []string{"first.test", "second.test", "*.test-zone.com", "www.test-zone.com"}
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	now := time.Now().UTC()
	oldMetrics := &protocol.Metrics{Time: now.Add(-time.Minute), Sites: []protocol.SiteMetrics{{SiteID: site.ID, Requests: 60}}}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: worker.NodeID, ConfirmOnline: true, Metrics: oldMetrics}, 200, worker.Token, nil)
	host := func(domain string, requests, serverErrors int64) protocol.HostMetrics {
		return protocol.HostMetrics{SiteID: site.ID, Host: domain, Requests: requests, Errors5xx: serverErrors}
	}
	newMetrics := &protocol.Metrics{Time: now, Hosts: []protocol.HostMetrics{
		host("first.test", 8, 0), host("second.test", 2, 1), host("cdn.test-zone.com", 4, 2),
		host("www.test-zone.com", 5, 0), host("unconfigured.test", 100, 0),
	}}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: worker.NodeID, ConfirmOnline: true, Metrics: newMetrics}, 200, worker.Token, nil)
	var rows []protocol.HostMetrics
	f.call("GET", "/api/reports?range=1h&group=host", nil, 200, "", &rows)
	if len(rows) != 4 {
		t.Fatalf("expected four matching domains, got %+v", rows)
	}
	for _, want := range []protocol.HostMetrics{host("first.test", 8, 0), host("second.test", 2, 1), host("*.test-zone.com", 4, 2), host("www.test-zone.com", 5, 0)} {
		found := false
		for _, row := range rows {
			found = found || row == want
		}
		if !found {
			t.Fatalf("missing %+v in %+v", want, rows)
		}
	}
}
