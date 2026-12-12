package master

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"super-ngp/internal/protocol"
)

func TestSyncCapacityIncludesEnvelopeAndDecodedBytes(t *testing.T) {
	snap := protocol.Snapshot{
		Revision:     100,
		Certificates: []protocol.Certificate{{ID: "cert", ChainPEM: strings.Repeat("PEM\n", 500), KeyPEM: "key"}},
		Challenges:   []protocol.Challenge{{Domain: "example.test", Token: "abc", KeyAuthorization: "abc.def"}},
		Sites:        []protocol.Site{{Name: "<encoded>", Domains: []string{"example.test"}}},
	}
	snapshot, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	response := protocol.SyncResponse{CompactHeartbeat: true, Snapshot: &snap}
	request := httptest.NewRequest("POST", protocol.SyncPath, nil)
	request.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	send(w, request, 200, response)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("expected a compressed response")
	}
	reader, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil || len(decoded) != syncBytes(len(snapshot)) {
		t.Fatalf("decoded bytes=%d, budget=%d, err=%v", len(decoded), syncBytes(len(snapshot)), err)
	}
	for _, delta := range []int{-1, 0, 1} {
		plan := publicationPlan{Action: "sync"}
		err := plan.checkSize(snap, protocol.MaxResponseBytes-syncBytes(0)+delta, true)
		if (err != nil) != (delta > 0) || plan.SyncBytes != protocol.MaxResponseBytes+delta || plan.SyncLimitBytes != protocol.MaxResponseBytes || plan.LargestService != snap.Sites[0].Name {
			t.Fatalf("wrong capacity check at offset %d: %+v, %v", delta, plan, err)
		}
	}
}

func TestOversizedSnapshotDoesNotCreateTarget(t *testing.T) {
	f := newFixture(t)
	n := f.joined("large")
	first := f.publish(n.NodeID)
	node := storedNode(f, n.NodeID)
	// The reviewed payload fits exactly at revision 0. The assigned revision
	// 10 needs one more byte, so insertion must still enforce the wire limit.
	snap := protocol.Snapshot{LogPolicy: protocol.LogPolicy{HTTPExtra: "x"}}
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	snap.LogPolicy.HTTPExtra += strings.Repeat("x", protocol.MaxResponseBytes-syncBytes(len(body)))
	err = transaction(f.core.db, func(tx *sql.Tx) error { return insertRevision(tx, &node, snap, 9) })
	if code, _ := statusOf(err); code != 409 || storedNode(f, n.NodeID).DesiredRevision != first {
		t.Fatalf("bad result %v", err)
	}
	var count int
	if err := f.core.db.QueryRow("SELECT count(*) FROM revisions WHERE worker=?", n.NodeID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unusable history entry was committed: %d, %v", count, err)
	}
}
