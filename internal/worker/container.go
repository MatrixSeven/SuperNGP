package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Container runs the image's Worker directly; Docker owns restarts and upgrades.
func Container(ctx context.Context, opts LocalOptions, tokenFile string) error {
	if err := enrollContainer(ctx, opts, tokenFile); err != nil {
		return err
	}
	return runAgent(ctx, opts.DataDir, opts.Version, true)
}

func enrollContainer(ctx context.Context, opts LocalOptions, tokenFile string) error {
	dir := opts.DataDir
	if _, err := os.Stat(filepath.Join(dir, "identity.json")); err == nil {
		// An existing volume must start even if the original secret is no
		// longer mounted. Only a fresh rejoin request rotates the credential.
		if err := checkEnrollment(dir, "", opts.Master, true); err != nil {
			return err
		}
		path := filepath.Join(dir, "rejoin-token")
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := Rejoin(ctx, dir, strings.TrimSpace(string(b)), opts.Version); err != nil {
			// A failed credential rotation must not block local Nginx recovery.
			fmt.Fprintln(os.Stderr, "Worker rejoin failed, keeping the original identity:", err)
			return nil
		}
		return os.Remove(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if opts.Master == "" {
		return errors.New("set NGP_MASTER for first enrollment")
	}
	managed := filepath.Join(dir, "join-token")
	if tokenFile == "" && opts.Token == "" {
		tokenFile = managed
	}
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return fmt.Errorf("read join token (NGP_JOIN_TOKEN_FILE or NGP_JOIN_TOKEN): %w", err)
		}
		opts.Token = strings.TrimSpace(string(b))
	}
	if opts.Token == "" {
		return errors.New("empty join token (NGP_JOIN_TOKEN_FILE or NGP_JOIN_TOKEN)")
	}
	// Seed the volume once. Replacing the Worker image must never change the
	// Nginx version (or the rollback target for an OpenResty upgrade).
	dest := filepath.Join(dir, "runtime", "nginx")
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		src, err := os.Open(opts.Nginx)
		if err != nil {
			return err
		}
		defer src.Close()
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := atomicCopy(dest, src, 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	opts.Nginx = dest
	if err := Join(ctx, opts); err != nil {
		return err
	}
	// Never modify externally managed, possibly read-only Docker secrets.
	if tokenFile == managed {
		return os.Remove(managed)
	}
	return nil
}

func (r *Runtime) shutdownContainer() {
	if _, ok := r.actual(); !ok {
		return
	}
	if err := r.invoke("entry.conf", "-s", "quit"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	// The container exits with us. Allow active connections to drain first.
	pid := filepath.Join(r.Dir, "nginx.pid")
	for {
		if _, err := os.Stat(pid); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
