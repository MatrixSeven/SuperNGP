package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type onlineRecord struct {
	Nonce         string `json:"nonce"`
	NodeID        string `json:"nodeId"`
	SupervisorPID int    `json:"supervisorPid,omitempty"`
	Error         string `json:"error,omitempty"`
}

type OnlineCheck struct {
	dir     string
	lock    *os.File
	request onlineRecord
}

func CheckEnrollment(dir, node, master string) error {
	return checkEnrollment(dir, node, master, false)
}

func CheckUninstall(dir, node string) error {
	if !identifier.MatchString(node) {
		return errors.New("uninstall requires --expect-node with the original machine ID")
	}
	return checkEnrollment(dir, node, "", true)
}

func checkEnrollment(dir, node, master string, allowDetached bool) error {
	var id identity
	if err := readJSON(filepath.Join(dir, "identity.json"), &id); err != nil {
		return fmt.Errorf("first enroll with join --register-only: %w", err)
	}
	if id.NodeID == "" || id.Master == "" || id.Token == "" && !allowDetached {
		return errors.New("incomplete Worker enrollment")
	}
	if node != "" && node != id.NodeID {
		return errors.New("数据目录已登记其他 Worker 节点，请核对 --data-dir")
	}
	if master != "" {
		want, err := validateMaster(master, true)
		if err != nil {
			return err
		}
		got, err := validateMaster(id.Master, true)
		if err != nil {
			return err
		}
		if want != got {
			return errors.New("数据目录已登记其他 Master，请核对 --data-dir")
		}
	}
	return nil
}

func BeginOnlineCheck(dir string) (*OnlineCheck, error) {
	var id identity
	if err := readJSON(filepath.Join(dir, "identity.json"), &id); err != nil {
		return nil, fmt.Errorf("read Worker enrollment: %w", err)
	}
	if id.NodeID == "" || id.Token == "" {
		return nil, errors.New("incomplete Worker enrollment")
	}
	nonce, err := newID()
	if err != nil {
		return nil, err
	}
	lock, err := acquire(dir, "install.lock")
	if err != nil {
		return nil, err
	}
	c := &OnlineCheck{dir: dir, lock: lock, request: onlineRecord{Nonce: nonce, NodeID: id.NodeID}}
	if err := writeJSON(filepath.Join(dir, "online-request.json"), c.request); err != nil {
		lock.Close()
		return nil, err
	}
	return c, nil
}
func (c *OnlineCheck) Close() {
	_ = os.Remove(filepath.Join(c.dir, "online-request.json"))
	_ = c.lock.Close()
}

func (c *OnlineCheck) Wait(ctx context.Context, servicePID func(context.Context) (int, error)) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	last := "等待后台 Agent 完成此轮 Master 认证同步"
	for {
		var receipt onlineRecord
		err := readJSON(filepath.Join(c.dir, "online-receipt.json"), &receipt)
		pid, stateErr := servicePID(ctx)
		switch {
		case stateErr != nil && ctx.Err() == nil:
			last = stateErr.Error()
		case err != nil && !errors.Is(err, os.ErrNotExist):
			last = err.Error()
		case stateErr == nil && pid > 0 && err == nil && receipt.Nonce == c.request.Nonce && receipt.NodeID == c.request.NodeID && receipt.SupervisorPID == pid:
			if receipt.Error == "" {
				return nil
			}
			last = receipt.Error
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("未确认节点 %s 已同步：%s (%w)", c.request.NodeID, last, ctx.Err())
		case <-ticker.C:
		}
	}
}

func pendingOnlineCheck(dir, node string) onlineRecord {
	var c onlineRecord
	if err := readJSON(filepath.Join(dir, "online-request.json"), &c); err != nil || !identifier.MatchString(c.Nonce) || c.NodeID != node {
		return onlineRecord{}
	}
	return c
}

func reportOnlineCheck(dir string, pending onlineRecord, syncErr error, last *onlineRecord) error {
	if pending.Nonce == "" {
		return nil
	}
	pending.SupervisorPID = os.Getppid()
	if syncErr != nil {
		pending.Error = syncErr.Error()
	}
	if pending == *last {
		return nil
	}
	if err := writeJSON(filepath.Join(dir, "online-receipt.json"), pending); err != nil {
		return err
	}
	*last = pending
	return nil
}
