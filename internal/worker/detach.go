package worker

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"super-ngp/internal/protocol"
)

func (r *Runtime) runDetached(ctx context.Context, id identity) error {
	if id.DetachPending {
		client := newAPI(id)
		var previousError string
		for ctx.Err() == nil {
			var receipt struct{ Detached bool }
			err := client.post(ctx, protocol.DetachPath, struct{}{}, &receipt)
			var status *statusError
			// A crash or lost response after Master revoked this credential yields 401 on retry.
			if err == nil && receipt.Detached || errors.As(err, &status) && status.code == http.StatusUnauthorized {
				id.Token, id.DetachPending = "", false
				if err := writeJSON(filepath.Join(filepath.Dir(r.Dir), "identity.json"), id); err != nil {
					return err
				}
				break
			}
			if err != nil && err.Error() != previousError {
				previousError = err.Error()
				r.note("warn", "detach confirmation: "+previousError)
			}
			if !pause(ctx, 5*time.Second) {
				return nil
			}
		}
	}
	// Keep the local supervisor and its last confirmed Nginx config available after reboot.
	// A local rejoin updates the same data directory and restarts the supervisor.
	r.note("info", "management detached; keeping the last Nginx configuration")
	for pause(ctx, 10*time.Second) {
		if live, ok := r.actual(); r.state.Revision > 0 && (!ok || live != r.state.Revision) {
			if err := r.recover(); err != nil {
				r.note("error", "unmanaged nginx recovery: "+err.Error())
			}
		}
		if err := r.rotate(); err != nil {
			r.note("warn", "unmanaged log rotation: "+err.Error())
		}
	}
	return nil
}
