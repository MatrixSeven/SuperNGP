package master

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestWorkerSnapshotResponseGzip(t *testing.T) {
	f := newFixture(t)
	node := f.joined("compression")
	for i := range 12 {
		f.site(node.NodeID, fmt.Sprintf("service-%d", i), 8080)
	}
	revision := f.publish(node.NodeID)
	report := protocol.SyncRequest{
		NodeID: node.NodeID, Version: "fixture", NginxVersion: "nginx/1.26.3",
		Capabilities: []string{protocol.CompactHeartbeatCapability}, ConfirmOnline: true,
	}
	f.call(http.MethodPost, protocol.SyncPath, report, http.StatusOK, node.Token, nil)
	report.NodeInfoTag = protocol.NodeInfoTag(report.Version, report.NginxVersion, report.Capabilities)
	report.Version, report.NginxVersion, report.Capabilities = "", "", nil

	fetch := func(encoding string) (http.Header, bool, []byte) {
		t.Helper()
		payload, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, f.server.URL+protocol.HeartbeatPath, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+node.Token)
		if encoding != "" {
			req.Header.Set("Accept-Encoding", encoding)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("worker response: %d, %v", res.StatusCode, err)
		}
		return res.Header, res.Uncompressed, body
	}

	headers, _, plain := fetch("identity")
	if len(plain) < jsonGzipMinSize || !strings.Contains(headers.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected a large snapshot and a negotiation header, got %d bytes (%v)", len(plain), headers)
	}
	headers, _, rejected := fetch("gzip;q=0, *;q=0.5")
	if headers.Get("Content-Encoding") != "" || !bytes.Equal(plain, rejected) {
		t.Fatal("gzip;q=0 must return the same identity response")
	}
	headers, _, compressed := fetch("gzip;q=0.8")
	if headers.Get("Content-Encoding") != "gzip" || len(compressed) >= len(plain) {
		t.Fatalf("explicit gzip was not negotiated: %v", headers)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(plain, decoded) {
		t.Fatalf("decoded snapshot differs: %v", err)
	}
	_, transparent, decoded := fetch("")
	if !transparent || !bytes.Equal(plain, decoded) {
		t.Fatal("the standard Go client did not transparently decode the response")
	}
	var result protocol.SyncResponse
	if err := json.Unmarshal(decoded, &result); err != nil || result.Snapshot == nil || result.Snapshot.Revision != revision {
		t.Fatalf("unexpected revision in decoded response: %v", err)
	}
	report.AppliedRevision = revision
	headers, _, body := fetch("gzip")
	if headers.Get("Content-Encoding") != "" || bytes.Contains(body, []byte(`"snapshot"`)) {
		t.Fatal("an up-to-date heartbeat must not include or compress a snapshot")
	}
}
