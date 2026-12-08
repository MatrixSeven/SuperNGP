package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func Uninstall(ctx context.Context, dir, node string, unregister func() error) error {
	if err := CheckUninstall(dir, node); err != nil {
		return err
	}
	supervisor, err := acquire(dir, "supervisor.lock")
	if err != nil {
		return err
	}
	defer supervisor.Close()
	agent, err := acquire(dir, "worker.lock")
	if err != nil {
		return err
	}
	defer agent.Close()
	if err := CheckUninstall(dir, node); err != nil {
		return err
	}
	if err := shutdownForUninstall(ctx, dir); err != nil {
		return err
	}
	// Clean only our private runtime and state. External logs, site roots and the
	// system Nginx package can be shared by other software on the same host.
	for _, entry := range []string{"nginx", "versions", "runtime", "acme", "upgrade.json", "online-request.json", "online-receipt.json", "install.lock"} {
		if err := os.RemoveAll(filepath.Join(dir, entry)); err != nil {
			return err
		}
	}
	if err := unregister(); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "identity.json")); err != nil {
		return err
	}
	if err := errors.Join(agent.Close(), supervisor.Close()); err != nil {
		return err
	}
	for _, lock := range []string{"worker.lock", "supervisor.lock"} {
		if err := os.Remove(filepath.Join(dir, lock)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Leave directories containing anything other than Super NGP's managed files.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}

func shutdownForUninstall(ctx context.Context, dir string) error {
	var id identity
	if err := readJSON(filepath.Join(dir, "identity.json"), &id); err != nil {
		return err
	}
	var state runtimeState
	if err := readJSON(filepath.Join(dir, "nginx", "state.json"), &state); errors.Is(err, os.ErrNotExist) {
		return nil // Enrollment did not create a managed runtime.
	} else if err != nil {
		return err
	}
	r, err := openRuntime(dir, id.Nginx)
	if err != nil {
		return err
	}
	p := filepath.Join(r.Dir, "nginx.pid")
	if _, answering := r.actual(); answering {
		if err := r.invoke("entry.conf", "-s", "quit"); err != nil {
			return err
		}
	} else if b, err := os.ReadFile(p); err == nil {
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 0 {
			return errors.New("managed nginx PID file is invalid; check the process before uninstalling")
		}
		if processAlive(pid) {
			return errors.New("managed nginx PID still exists without its identity probe; check the process before uninstalling")
		}
		return nil
	} else if errors.Is(err, os.ErrNotExist) {
		return nil
	} else {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for deadline.Err() == nil {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		pause(deadline, 100*time.Millisecond)
	}
	return fmt.Errorf("nginx is still draining connections; retry uninstall when it exits: %w", deadline.Err())
}
