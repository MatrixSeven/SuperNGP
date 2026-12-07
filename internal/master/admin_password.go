package master

import (
	"context"
	"database/sql"
	"errors"

	"golang.org/x/crypto/bcrypt"
)

// ResetAdminPassword is local to the Master host. All prior password and
// WeChat sessions are revoked with the password change in the same transaction.
func ResetAdminPassword(ctx context.Context, dataDir, password string) error {
	if len(password) < 10 || len(password) > 72 {
		return errors.New("set SUPER_NGP_ADMIN_PASSWORD to a new password of 10 to 72 bytes")
	}
	path, err := existingMasterDB(dataDir)
	if err != nil {
		return err
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		return err
	}
	return transaction(db, func(tx *sql.Tx) error {
		admin, err := load[administrator](tx, "system", "admin")
		if err != nil {
			return err
		}
		admin.Hash = digest
		if err := put(tx, "system", "admin", admin); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM sessions")
		return err
	})
}
