package master

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestConditionalInventoryRequiresSessionAndInvalidatesOnEdit(t *testing.T) {
	f := newFixture(t)
	node := f.joined("conditional")
	first := f.site(node.NodeID, "one", 8081)
	for index := range 12 {
		f.site(node.NodeID, strings.Repeat("a", index+1), 8081)
	}
	const path = "/api/services?view=summary"
	get := func(client *http.Client, endpoint, tag, coding string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, f.server.URL+endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("If-None-Match", tag)
		req.Header.Set("Accept-Encoding", coding)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, b
	}
	res, plain := get(f.client, path, "", "identity")
	tag := res.Header.Get("ETag")
	if res.StatusCode != 200 || tag == "" || res.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected initial response %d %v", res.StatusCode, res.Header)
	}
	packed, compressed := get(f.client, path, "", "gzip")
	if packed.Header.Get("Content-Encoding") != "gzip" || packed.Header.Get("ETag") != tag || len(compressed) >= len(plain) {
		t.Fatalf("unexpected compressed response %v", packed.Header)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(data, plain) {
		t.Fatal("compressed and identity bodies differ")
	}
	fresh, body := get(f.client, path, tag, "gzip")
	if fresh.StatusCode != http.StatusNotModified || len(body) != 0 || !strings.Contains(fresh.Header.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected an empty 304 with encoding negotiation, got %d (%d bytes, %v)", fresh.StatusCode, len(body), fresh.Header)
	}
	denied, _ := get(http.DefaultClient, path, tag, "identity")
	if denied.StatusCode != http.StatusUnauthorized || denied.Header.Get("ETag") != "" {
		t.Fatalf("unauthenticated request got %d %v", denied.StatusCode, denied.Header)
	}
	first.Name = "edited"
	f.call("PUT", "/api/services/"+first.ID, first, 200, "", nil)
	changed, body := get(f.client, path, tag, "identity")
	if changed.StatusCode != 200 || changed.Header.Get("ETag") == tag || !bytes.Contains(body, []byte("edited")) {
		t.Fatal("edit did not change the service validator")
	}
}

func TestDeploymentBatchOnlyReturnsSelectedDomainState(t *testing.T) {
	f := newFixture(t)
	node := f.joined("edge")
	selected := f.site(node.NodeID, "selected", 8181)
	other := f.site(node.NodeID, "other", 8181)
	ackActiveConfig(t, f, node, f.publish(node.NodeID), "")

	var rows []struct {
		ServiceID   string
		Deployments []struct {
			NodeID      string
			AppliedSite map[string]any
		}
	}
	body := f.call("GET", "/api/services/deployments?ids="+selected.ID, nil, 200, "", &rows)
	if bytes.Contains(body, []byte(other.ID)) || len(rows) != 1 || rows[0].ServiceID != selected.ID ||
		len(rows[0].Deployments) != 1 || rows[0].Deployments[0].NodeID != node.NodeID {
		t.Fatalf("wrong deployment selection: %s", body)
	}
	state := rows[0].Deployments[0].AppliedSite
	if _, exists := state["routes"]; exists || state["enabled"] != true || len(state["domains"].([]any)) != 1 {
		t.Fatalf("unexpected deployment projection: %v", state)
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: node.NodeID}, 401, "", nil)
}
