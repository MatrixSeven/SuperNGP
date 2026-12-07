package master

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
	"super-ngp/internal/protocol"
)

func existingMasterDB(dataDir string) (string, error) {
	path := filepath.Join(dataDir, "master.db")
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("Master database is not a regular file")
	}
	return path, nil
}

// Backup writes a new private directory with a consistent SQLite snapshot and
// the files referenced by it. A failure leaves no usable-looking destination.
func Backup(ctx context.Context, dataDir, output, environmentFile string) error {
	if output == "" {
		return errors.New("backup requires --output")
	}
	database, err := existingMasterDB(dataDir)
	if err != nil {
		return err
	}
	absoluteData, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	absoluteOutput, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absoluteData, absoluteOutput)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("put the backup outside the Master data directory")
	}
	if _, err := os.Lstat(absoluteOutput); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("backup destination already exists")
	}
	parent := filepath.Dir(absoluteOutput)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".super-ngp-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	snapshot := filepath.Join(stage, "master.db")
	if err := backupSQLite(ctx, database, snapshot); err != nil {
		return fmt.Errorf("backup SQLite: %w", err)
	}
	releases, err := backupReleases(ctx, snapshot)
	if err != nil {
		return err
	}
	for _, release := range releases {
		if len(release.ID) != 16 || !isHex(release.ID) {
			return errors.New("backup contains an invalid Worker release ID")
		}
		name := filepath.Join("releases", release.ID)
		if err := copyBackupFile(filepath.Join(dataDir, name), filepath.Join(stage, name), &release); err != nil {
			return fmt.Errorf("back up Worker release %s: %w", release.ID, err)
		}
	}
	if err := backupACME(dataDir, stage); err != nil {
		return fmt.Errorf("backup ACME accounts: %w", err)
	}
	err = copyBackupFile(filepath.Join(dataDir, "initial-admin-password"), filepath.Join(stage, "initial-admin-password"), nil)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if environmentFile != "" {
		if err := copyBackupFile(environmentFile, filepath.Join(stage, "deployment.env"), nil); err != nil {
			return fmt.Errorf("backup deployment environment: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(stage, absoluteOutput)
}

func isHex(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil
}

func backupSQLite(ctx context.Context, source, destination string) error {
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		return err
	}
	if err := conn.Raw(func(driver any) error {
		c, ok := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite driver does not support online backup")
		}
		copy, err := c.NewBackup(destination)
		if err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, copy.Finish())
			}
			more, err := copy.Step(256)
			if err != nil || !more {
				return errors.Join(err, copy.Finish())
			}
		}
	}); err != nil {
		return err
	}
	return os.Chmod(destination, 0600)
}

func backupReleases(ctx context.Context, snapshot string) ([]protocol.Release, error) {
	db, err := sql.Open("sqlite", snapshot)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity); err != nil {
		return nil, err
	}
	if integrity != "ok" {
		return nil, errors.New("backup SQLite integrity check failed")
	}
	if _, err := load[administrator](db, "system", "admin"); err != nil {
		return nil, fmt.Errorf("backup is missing its administrator record: %w", err)
	}
	return list[protocol.Release](db, "release")
}

func backupACME(dataDir, stage string) error {
	root := filepath.Join(dataDir, "acme")
	return filepath.WalkDir(root, func(path string, info fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.IsDir() || info.Name() != "key.der" && info.Name() != "registration.json" {
			return nil
		}
		relative, err := filepath.Rel(dataDir, path)
		if err != nil {
			return err
		}
		return copyBackupFile(path, filepath.Join(stage, relative), nil)
	})
}

func copyBackupFile(source, destination string, release *protocol.Release) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	var w io.Writer = output
	digest := sha256.New()
	if release != nil {
		w = io.MultiWriter(output, digest)
	}
	n, writeErr := io.Copy(w, input)
	err = errors.Join(writeErr, output.Sync(), output.Close())
	if err == nil && release != nil && (release.Size != n || release.SHA256 != hex.EncodeToString(digest.Sum(nil))) {
		return errors.New("Worker release size or checksum doesn't match the backup database")
	}
	return err
}
