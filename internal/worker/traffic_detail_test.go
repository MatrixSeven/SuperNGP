package worker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestTrafficDetailAggregatesRetainedLogs(t *testing.T) {
	r := &Runtime{Dir: t.TempDir()}
	since := time.Now().UTC().Truncate(time.Second)
	for _, suffix := range []string{"", ".1"} {
		path := r.logPath("access") + suffix
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		encoder := json.NewEncoder(file)
		rows := []protocol.LogEntry{
			{Time: since, SiteID: "shop", Host: "shop.test", Method: "GET", Path: "/asset?x=1", Bytes: 500},
			{Time: since, SiteID: "shop", Host: "second.test", Method: "GET", Path: "/asset", Bytes: 200},
			{Time: since, SiteID: "other", Host: "other.test", Method: "GET", Path: "/asset", Bytes: 9000},
			{Time: since.Add(2 * time.Second), SiteID: "shop", Host: "shop.test", Method: "GET", Path: "/late", Bytes: 7000},
		}
		if suffix == ".1" {
			rows = append([]protocol.LogEntry{{Time: since.Add(-time.Second), SiteID: "shop", Host: "shop.test", Method: "GET", Path: "/old", Bytes: 7000}}, rows...)
		}
		for _, row := range rows {
			if err := encoder.Encode(row); err != nil {
				t.Fatal(err)
			}
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	result := r.query(protocol.LogQuery{Traffic: true, SiteID: "shop", Since: since, Until: since.Add(time.Second), Limit: 10})
	got := result.Traffic
	if result.Error != "" || got == nil || got.Requests != 4 || got.Bytes != 1400 || len(got.Paths) != 2 ||
		got.Paths[0].Path != "/asset" || got.Paths[0].Bytes != 1000 || got.Paths[0].Requests != 2 ||
		got.First == nil || !got.First.Before(since) {
		t.Fatalf("traffic detail: %+v, %s", got, result.Error)
	}
}
