package master

import (
	"net/url"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestMachineGroupingFallsBackForLocalhost(t *testing.T) {
	a := Node{ID: "one", Hostname: "localhost", Address: "192.0.2.10"}
	b := Node{ID: "two", Hostname: "LOCALHOST.", Address: "192.0.2.20"}
	if machineID(a) != a.Address || machineID(b) != b.Address {
		t.Fatal("generic hostnames grouped distinct addresses")
	}
	a.Address = "127.0.0.1"
	if machineID(a) != a.ID {
		t.Fatal("loopback address should fall back to machine record")
	}
	a.Hostname, b.Hostname = "shared-host", "shared-host"
	if machineID(a) != machineID(b) {
		t.Fatal("a shared named host should retain its existing reporting group")
	}
}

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
		var series []seriesPoint
		f.call("GET", "/api/metrics/series?"+url.Values{
			"range": {"1h"}, "group": {"host"}, "id": {site.ID}, "host": {want.Host},
		}.Encode(), nil, 200, "", &series)
		var requests, errors5xx int64
		for _, row := range series {
			requests += row.Requests
			errors5xx += row.Errors5xx
		}
		if requests != want.Requests || errors5xx != want.Errors5xx {
			t.Fatalf("unexpected series for %s: requests=%d errors5xx=%d, want %+v", want.Host, requests, errors5xx, want)
		}

	}
}
