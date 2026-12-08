package master

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func restoredMaster(t *testing.T, dir, restoreID string) *fixture {
	t.Helper()
	s, e := New(Options{DataDir: dir, RestoreID: restoreID, Password: "test-only-password"})
	if e != nil {
		t.Fatal(e)
	}
	h := httptest.NewServer(s)
	jar, _ := cookiejar.New(nil)
	f := &fixture{t, s, h, &http.Client{Jar: jar}}
	t.Cleanup(func() { h.Close(); s.Close() })
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "test-only-password"}, 200, "", nil)
	return f
}

func receipt(f *fixture, n protocol.JoinResponse, applied, attempted, water int64, failure string) protocol.SyncResponse {
	f.t.Helper()
	var out protocol.SyncResponse
	in := protocol.SyncRequest{NodeID: n.NodeID, Version: "test", AppliedRevision: applied, AttemptedRevision: attempted, RevisionHighWater: water, ApplyError: failure, Capabilities: []string{"revision-high-water"}, Metrics: &protocol.Metrics{Time: time.Now().Add(-time.Minute)}}
	f.call("POST", protocol.SyncPath, in, 200, n.Token, &out)
	return out
}
func storedNode(f *fixture, id string) Node {
	f.t.Helper()
	n, e := load[Node](f.core.db, "node", id)
	if e != nil {
		f.t.Fatal(e)
	}
	return n
}
func authorizeRestore(f *fixture, id string, want int) Node {
	f.t.Helper()
	n := storedNode(f, id)
	var result Node
	f.call("POST", "/api/nodes/"+id+"/recover", map[string]any{"restoreId": n.Recovery.RestoreID, "highWater": n.Recovery.HighWater, "allowEmpty": true}, want, "", &result)
	return result
}

func TestRestoreSQLiteBackupReconcilesEachWorkerIndependently(t *testing.T) {
	origin := newFixture(t)
	a, b := origin.joined("a"), origin.joined("b")
	pending, token := origin.node("pending")
	retired := origin.joined("old")
	origin.call("POST", "/api/nodes/"+retired.NodeID+"/retire", nil, 200, "", nil)
	site := origin.site(a.NodeID, "before", 8181)
	oldA := origin.publish(a.NodeID)
	oldB := origin.publish(b.NodeID)
	receipt(origin, a, oldA, oldA, oldA, "")
	receipt(origin, b, oldB, oldB, oldB, "")
	dir := t.TempDir()
	if _, e := origin.core.db.Exec("VACUUM INTO ?", filepath.Join(dir, "master.db")); e != nil {
		t.Fatal(e)
	}
	site.Name = "after-backup"
	origin.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	actualA := origin.publish(a.NodeID)
	attemptedA := origin.publish(a.NodeID)
	origin.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, AttemptedRevision: attemptedA + 100}, 400, a.Token, nil)
	origin.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, AppliedRevision: actualA, RevisionHighWater: attemptedA + 100}, 409, a.Token, nil)
	// Restore the older SQLite file: this fixture has no rows for actualA or attemptedA.
	f := restoredMaster(t, dir, "drill-1")
	originalURL, _ := url.Parse(origin.server.URL)
	req, _ := http.NewRequest("GET", f.server.URL+"/api/session", nil)
	for _, cookie := range origin.client.Jar.Cookies(originalURL) {
		req.AddCookie(cookie)
	}
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("restored session remained valid")
	}
	if _, e := load[Node](f.core.db, "node", pending); e != nil {
		t.Fatal(e)
	}
	f.call("POST", protocol.JoinPath, joinInput(token), 401, "", nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: retired.NodeID}, 401, retired.Token, nil)
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID}, 403, b.Token, nil)
	f.call("POST", "/api/nodes/"+a.NodeID+"/publish", nil, 409, "", nil)
	authorizeRestore(f, a.NodeID, 409)
	if out := receipt(f, b, oldB, oldB, oldB, ""); out.Snapshot != nil {
		t.Fatal("delivered during observation")
	}
	bNext := authorizeRestore(f, b.NodeID, 200).DesiredRevision
	if bNext != actualA {
		t.Fatalf("test expected a real post-backup numerical collision, b=%d old A=%d", bNext, actualA)
	}
	// Even the same node's matching number before first delivery is not proof.
	if out := receipt(f, b, bNext, bNext, bNext, ""); out.Snapshot != nil {
		t.Fatal("accepted an undelivered revision")
	}
	bState := storedNode(f, b.NodeID)
	if bState.AppliedRevision != 0 || bState.Recovery.State != "observed" {
		t.Fatalf("accepted reused revision: %#v", bState)
	}
	bNext = authorizeRestore(f, b.NodeID, 200).DesiredRevision
	if out := receipt(f, b, oldB, oldB, oldB, ""); out.Snapshot == nil || out.Snapshot.Revision != bNext {
		t.Fatal("fresh B snapshot not delivered")
	}
	receipt(f, b, bNext, bNext, bNext, "")
	if storedNode(f, b.NodeID).Recovery.State != "complete" {
		t.Fatal("B did not reconcile")
	}
	if n := storedNode(f, a.NodeID); n.Recovery.State != "waiting" || n.AppliedRevision != 0 {
		t.Fatal("B authorized an offline A")
	}
	if out := receipt(f, a, actualA, attemptedA, attemptedA, "old failure"); out.Snapshot != nil || out.Release != nil || out.CertificateJob != nil {
		t.Fatal("acted on unreviewed A report")
	}
	n := storedNode(f, a.NodeID)
	if n.AppliedRevision != 0 || n.Recovery.ReportedApplied != actualA || n.Recovery.ReportedAttempted != attemptedA {
		t.Fatal("A observation lost or wrongly reconciled")
	}
	aNew := authorizeRestore(f, a.NodeID, 200)
	if aNew.DesiredRevision <= attemptedA || aNew.DesiredRevision <= bNext {
		t.Fatal("reused node or global highwater")
	}
	out := receipt(f, a, actualA, attemptedA, attemptedA, "")
	if out.Snapshot == nil || out.Snapshot.Sites[0].Name != "before" {
		t.Fatal("expected backed-up frozen snapshot")
	}
	receipt(f, a, actualA, aNew.DesiredRevision, aNew.DesiredRevision, "nginx validation failed")
	n = storedNode(f, a.NodeID)
	if n.AppliedRevision != 0 || n.Recovery.ReportedApplied != actualA || n.Recovery.Error == "" {
		t.Fatal("failed restore falsely marked applied")
	}
	retry := authorizeRestore(f, a.NodeID, 200)
	receipt(f, a, actualA, aNew.DesiredRevision, aNew.DesiredRevision, "")
	receipt(f, a, retry.DesiredRevision, retry.DesiredRevision, retry.DesiredRevision, "")
	if n = storedNode(f, a.NodeID); n.AppliedRevision != retry.DesiredRevision || n.Recovery.State != "complete" {
		t.Fatal("verified config not reconciled")
	}
	if e := f.core.beginRestore("drill-1"); e != nil {
		t.Fatal(e)
	}
	if n = storedNode(f, a.NodeID); n.Recovery.State != "complete" {
		t.Fatal("same restore ID restarted reconciliation")
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID, AppliedRevision: actualA}, 400, a.Token, nil)
}

func TestRecoveryRevokeLegacyAndEmptyDecision(t *testing.T) {
	f := newFixture(t)
	n := f.joined("legacy")
	if e := f.core.beginRestore("incident"); e != nil {
		t.Fatal(e)
	}
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "test-only-password"}, 200, "", nil)
	in := protocol.SyncRequest{NodeID: n.NodeID, AppliedRevision: 16, AttemptedRevision: 19, Metrics: &protocol.Metrics{Time: time.Now().Add(-time.Minute)}}
	f.call("POST", protocol.SyncPath, in, 200, n.Token, nil)
	path := "/api/nodes/" + n.NodeID + "/recover"
	f.call("POST", path, map[string]any{"restoreId": "incident", "highWater": 18, "allowLegacy": true, "allowEmpty": true}, 409, "", nil)
	f.call("POST", path, map[string]any{"restoreId": "incident", "highWater": 19, "allowEmpty": true}, 409, "", nil)
	f.call("POST", path, map[string]any{"restoreId": "incident", "highWater": 19, "allowLegacy": true}, 409, "", nil)
	f.call("POST", path+"/revoke", nil, 200, "", nil)
	f.call("POST", protocol.SyncPath, in, 401, n.Token, nil)
	var rot struct{ Token string }
	f.call("POST", "/api/nodes/"+n.NodeID+"/rejoin", nil, 200, "", &rot)
	var newAuth protocol.JoinResponse
	f.call("POST", protocol.JoinPath, joinInput(rot.Token), 200, "", &newAuth)
	f.call("POST", protocol.SyncPath, in, 200, newAuth.Token, nil)
	var result Node
	f.call("POST", path, map[string]any{"restoreId": "incident", "highWater": 19, "allowLegacy": true, "allowEmpty": true, "legacyHighWater": 45}, 200, "", &result)
	if result.DesiredRevision <= 45 {
		t.Fatal("failed to account for attempted revision after reenrollment")
	}
}

func TestReapplyUsesFrozenSnapshotAndChecksChallenges(t *testing.T) {
	f := newFixture(t)
	n := f.joined("edge")
	p := "/api/nodes/" + n.NodeID + "/reapply"
	f.call("POST", p, nil, 409, "", nil)
	site := f.site(n.NodeID, "original", 8787)
	first := f.publish(n.NodeID)
	receipt(f, n, first, first, first, "")
	site.Name = "unpublished"
	f.call("PUT", "/api/services/"+site.ID, site, 200, "", nil)
	var out struct{ Revision int64 }
	f.call("POST", p, nil, 200, "", &out)
	snap, e := revision(f.core.db, n.NodeID, out.Revision)
	if e != nil || out.Revision <= first || snap.Sites[0].Name != "original" {
		t.Fatalf("reapply %#v %v", snap, e)
	}
	retry := receipt(f, n, first, first, first, "")
	if retry.Snapshot == nil || retry.Snapshot.Revision != out.Revision {
		t.Fatal("already active Worker missed reapplication")
	}
	if e := transaction(f.core.db, func(tx *sql.Tx) error {
		node, e := load[Node](tx, "node", n.NodeID)
		if e != nil {
			return e
		}
		snap.Challenges = []protocol.Challenge{{Domain: "original.test", Token: "token", KeyAuthorization: "token.auth"}}
		return saveRevision(tx, &node, snap)
	}); e != nil {
		t.Fatal(e)
	}
	f.call("POST", p, nil, 409, "", nil)
}

func TestHistoryRetentionProtectsUnknownAndActiveRevisions(t *testing.T) {
	f := newFixture(t)
	a := f.joined("edge")
	var ids []int64
	for range 7 {
		ids = append(ids, f.publish(a.NodeID))
	}
	if _, e := f.core.db.Exec("UPDATE revisions SET created=100"); e != nil {
		t.Fatal(e)
	}
	f.call("PUT", "/api/history-retention", map[string]int{"days": 1, "keep": 1}, 200, "", nil)
	check := func(expected int) {
		t.Helper()
		var out struct{ Removed int }
		f.call("POST", "/api/history-retention/prune", nil, 200, "", &out)
		if out.Removed != expected {
			t.Fatalf("removed %d, expected %d", out.Removed, expected)
		}
	}
	check(0) // Enrolled, yet no acknowledged configuration.
	receipt(f, a, ids[3], ids[1], ids[3], "")
	m := migration{ID: "move", SourceID: a.NodeID, Status: "staged", SourceRevision: ids[0]}
	if e := put(f.core.db, "migration", m.ID, m); e != nil {
		t.Fatal(e)
	}
	check(0)
	if e := remove(f.core.db, "migration", m.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := f.core.db.Exec("INSERT INTO http01_jobs(id,certificate,worker,deadline,status,body) VALUES('job','cert','signer',1000,'active',json_object('ingress',json_object('x',json_array(?))))", a.NodeID); e != nil {
		t.Fatal(e)
	}
	check(0)
	if _, e := f.core.db.Exec("DELETE FROM http01_jobs WHERE id='job'"); e != nil {
		t.Fatal(e)
	}
	check(2) // Keep last attempted #2, active #4, and every unseen revision after it.
	if _, e := revision(f.core.db, a.NodeID, ids[1]); e != nil {
		t.Fatal(e)
	}
	if _, e := revision(f.core.db, a.NodeID, ids[0]); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("obsolete revision retained")
	}
}

func TestDeleteReleaseGuardsAssignedAndRunningVersions(t *testing.T) {
	f := newFixture(t)
	n := f.joined("edge")
	dir := filepath.Join(f.core.opts.DataDir, "releases")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	candidate := protocol.Release{ID: id(), OS: "linux", Arch: "amd64", Version: "next"}
	current := protocol.Release{ID: id(), OS: "linux", Arch: "amd64", Version: "v1"}
	unused := protocol.Release{ID: id(), OS: "linux", Arch: "amd64", Version: "unused"}
	for _, r := range []protocol.Release{unused, current, candidate} {
		if e := put(f.core.db, "release", r.ID, r); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, r.ID), []byte("test package"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	f.call("POST", "/api/nodes/"+n.NodeID+"/update", map[string]string{"release_id": candidate.ID}, 200, "", nil)
	f.call("DELETE", "/api/releases/"+candidate.ID, nil, 409, "", nil)
	f.call("DELETE", "/api/releases/"+current.ID, nil, 409, "", nil)
	worker, err := load[Node](f.core.db, "node", n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{
		NodeID: n.NodeID, Version: "v1", ConfirmOnline: true,
		Upgrade: &protocol.UpgradeResult{ReleaseID: candidate.ID, Attempt: worker.UpgradeAttempt, Status: "failed"},
	}, 200, n.Token, nil)
	f.call("DELETE", "/api/releases/"+candidate.ID, nil, 200, "", nil)
	worker, err = load[Node](f.core.db, "node", n.NodeID)
	if err != nil || worker.ReleaseID != "" || worker.Version != "v1" {
		t.Fatalf("deleting a failed package left a stale reference: %v", err)
	}
	f.call("DELETE", "/api/releases/"+unused.ID, nil, 200, "", nil)
	if _, e := os.Stat(filepath.Join(dir, unused.ID)); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("unassigned binary survived cleanup")
	}
	if _, e := load[protocol.Release](f.core.db, "release", unused.ID); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("release entry survived cleanup")
	}
	// Crash after metadata commit but before unlink: maintenance resumes only recorded deletions.
	orphan := id()
	if e := os.WriteFile(filepath.Join(dir, orphan), []byte("test package"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := put(f.core.db, "release-gc", orphan, orphan); e != nil {
		t.Fatal(e)
	}
	f.core.maintainNodes()
	if _, e := os.Stat(filepath.Join(dir, orphan)); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("pending garbage survived maintenance")
	}
	if _, e := os.Stat(filepath.Join(dir, current.ID)); e != nil {
		t.Fatal("removed an in-use binary")
	}
}

func TestRejoinChecksPersistedIdentityBeforeConsumingToken(t *testing.T) {
	f := newFixture(t)
	a, b := f.joined("current"), f.joined("other")
	var issued struct {
		Token   string
		Linux   string `json:"linux_rejoin_command"`
		Windows string `json:"windows_rejoin_command"`
	}
	f.call("POST", "/api/nodes/"+a.NodeID+"/rejoin", nil, 200, "", &issued)
	if issued.Linux == "" || issued.Windows == "" {
		t.Fatal("missing original-directory commands")
	}
	in := joinInput(issued.Token)
	f.call("POST", protocol.RejoinPath, in, 400, "", nil)
	in.ExpectedNodeID, in.ExpectedReleasePublicKey = b.NodeID, a.ReleasePublicKey
	f.call("POST", protocol.RejoinPath, in, 409, "", nil)
	in.ExpectedNodeID, in.ExpectedReleasePublicKey = a.NodeID, "untrusted"
	f.call("POST", protocol.RejoinPath, in, 409, "", nil)
	receipt(f, a, 0, 0, 0, "") // Old identity remains usable until the matching transaction succeeds.
	in.ExpectedReleasePublicKey = a.ReleasePublicKey
	var updated protocol.JoinResponse
	f.call("POST", protocol.RejoinPath, in, 200, "", &updated)
	if updated.NodeID != a.NodeID || updated.Token == a.Token {
		t.Fatal("rejoin did not rotate the original identity")
	}
	f.call("POST", protocol.SyncPath, protocol.SyncRequest{NodeID: a.NodeID}, 401, a.Token, nil)
	f.call("POST", protocol.RejoinPath, in, 401, "", nil)
	receipt(f, updated, 0, 0, 0, "")
}

func TestPendingWorkerThatJoinedAfterBackupEntersRecovery(t *testing.T) {
	f := newFixture(t)
	id, old := f.node("pending")
	if e := f.core.beginRestore("later"); e != nil {
		t.Fatal(e)
	}
	f.call("POST", "/api/login", map[string]string{"username": "admin", "password": "test-only-password"}, 200, "", nil)
	f.call("POST", protocol.JoinPath, joinInput(old), 401, "", nil)
	var rotated struct{ Token string }
	f.call("POST", "/api/nodes/"+id+"/rejoin", nil, 200, "", &rotated)
	var joined protocol.JoinResponse
	f.call("POST", protocol.JoinPath, joinInput(rotated.Token), 200, "", &joined)
	if out := receipt(f, joined, 17, 33, 41, ""); out.Snapshot != nil {
		t.Fatal("late node got stale configuration")
	}
	n := storedNode(f, id)
	if n.Recovery.State != "observed" || n.Recovery.HighWater != 41 || n.AppliedRevision != 0 {
		t.Fatalf("late node bypassed recovery: %#v", n)
	}
}
