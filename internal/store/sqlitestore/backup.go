package sqlitestore

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const backupDirName = "backups"

// BackupPath returns a timestamped backup path beside dbPath.
func BackupPath(dbPath, label string, now time.Time) string {
	name := fmt.Sprintf("%s.%s-%s.bak", filepath.Base(dbPath), label, now.UTC().Format("20060102T150405Z"))
	return filepath.Join(filepath.Dir(dbPath), backupDirName, name)
}

// BackupFile writes a verified copy of src to dest without migrating src; dest must not exist.
func BackupFile(src, dest string) error {
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("reading store %s: %w", src, err)
	}
	db, err := sql.Open("sqlite3", sqliteDSN(src))
	if err != nil {
		return fmt.Errorf("opening store %s: %w", src, err)
	}
	defer func() { _ = db.Close() }()

	return vacuumInto(db, dest)
}

// vacuumInto writes a consistent snapshot and removes it if verification fails.
func vacuumInto(db *sql.DB, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("creating backup directory: %w", err)
	}
	if _, err := db.Exec(`VACUUM INTO ?`, dest); err != nil {
		return fmt.Errorf("writing backup %s: %w", dest, err)
	}
	if _, err := verifyBackup(dest); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return nil
}

// verifyBackup verifies path and returns its schema version.
func verifyBackup(path string) (int, error) {
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	if err != nil {
		return 0, fmt.Errorf("opening backup %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()

	var check string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil {
		return 0, fmt.Errorf("checking backup %s: %w", path, err)
	}
	if check != "ok" {
		return 0, fmt.Errorf("backup %s failed integrity check: %s", path, check)
	}

	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("reading backup schema version: %w", err)
	}
	return version, nil
}

// Restore replaces dst with src and returns a backup of dst, when one exists.
// The caller must ensure nothing has dst open.
func Restore(src, dst string, now time.Time) (string, error) {
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("reading backup %s: %w", src, err)
	}
	version, err := verifyBackup(src)
	if err != nil {
		return "", err
	}
	if version > schemaVersion {
		return "", fmt.Errorf("backup schema version %d is newer than supported version %d", version, schemaVersion)
	}

	var preRestore string
	if _, err := os.Stat(dst); err == nil {
		preRestore = BackupPath(dst, "pre-restore", now)
		if err := BackupFile(dst, preRestore); err != nil {
			return "", fmt.Errorf("saving current store before restore: %w", err)
		}
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("reading backup %s: %w", src, err)
	}
	tmp := dst + ".restore-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", fmt.Errorf("writing restore file: %w", err)
	}
	// remove stale wal files before replacing the store
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dst + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("removing %s: %w", dst+suffix, err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("replacing store: %w", err)
	}
	return preRestore, nil
}
