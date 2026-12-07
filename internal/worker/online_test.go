package worker

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnlineCheckRequiresCurrentServiceSync(t *testing.T) {
	dir := t.TempDir()
	id := identity{NodeID: "my-node", Master: "https://master.test", Token: "bearer"}
	if err := writeJSON(filepath.Join(dir, "identity.json"), id); err != nil {
		t.Fatal(err)
	}
	if CheckEnrollment(dir, "other", id.Master) == nil || CheckEnrollment(dir, id.NodeID, "https://other.test") == nil {
		t.Fatal("accepted unrelated identity")
	}
	if err := CheckEnrollment(dir, id.NodeID, id.Master+"/"); err != nil {
		t.Fatal(err)
	}
	c, err := BeginOnlineCheck(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := BeginOnlineCheck(dir); err == nil {
		t.Fatal("concurrent wait replaced the current request")
	}
	for _, tc := range []struct {
		name                  string
		receipt               onlineRecord
		pid                   int
		serviceErr, errorText string
		want                  bool
	}{
		{"old nonce", onlineRecord{Nonce: "old", NodeID: id.NodeID, SupervisorPID: 5}, 5, "", "", false},
		{"other node", onlineRecord{Nonce: c.request.Nonce, NodeID: "other", SupervisorPID: 5}, 5, "", "", false},
		{"foreground process", onlineRecord{Nonce: c.request.Nonce, NodeID: id.NodeID, SupervisorPID: 9}, 5, "", "", false},
		{"service stopped", onlineRecord{Nonce: c.request.Nonce, NodeID: id.NodeID, SupervisorPID: 5}, 0, "inactive", "inactive", false},
		{"rejected bearer", onlineRecord{Nonce: c.request.Nonce, NodeID: id.NodeID, SupervisorPID: 5, Error: "HTTP 401"}, 5, "", "401", false},
		{"fresh service sync", onlineRecord{Nonce: c.request.Nonce, NodeID: id.NodeID, SupervisorPID: 5}, 5, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := writeJSON(filepath.Join(dir, "online-receipt.json"), tc.receipt); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			err := c.Wait(ctx, func(context.Context) (int, error) {
				if tc.serviceErr != "" {
					return 0, errors.New(tc.serviceErr)
				}
				return tc.pid, nil
			})
			if (err == nil) != tc.want || err != nil && !strings.Contains(err.Error(), tc.errorText) {
				t.Fatalf("result %v", err)
			}
		})
	}
}
