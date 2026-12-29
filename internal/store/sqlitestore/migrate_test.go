package sqlitestore

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

// legacySchema is the pre-versioning layout, which reports user_version 0.
const legacySchema = `
	CREATE TABLE entries (
		id TEXT PRIMARY KEY,
		content TEXT NOT NULL,
		tags TEXT NOT NULL,
		category TEXT NOT NULL,
		scope TEXT NOT NULL,
		score REAL NOT NULL,
		hit_count INTEGER NOT NULL,
		last_hit TIMESTAMP NOT NULL,
		created TIMESTAMP NOT NULL,
		source TEXT NOT NULL DEFAULT ''
	);
	INSERT INTO entries VALUES ('a', 'first', '[]', 'domain', 'global', 1, 0, '2026-01-01', '2026-01-01', 'test');
	INSERT INTO entries VALUES ('b', 'second', '[]', 'domain', 'global', 1, 0, '2026-01-01', '2026-01-01', 'test');
`

func execOn(t *testing.T, path string, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec(stmt)
	assert.NoError(t, err)
}

func countRows(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()
	var n int
	assert.NoError(t, db.QueryRow(`SELECT count(*) FROM entries`).Scan(&n))
	return n
}

func TestMigrate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setup       func(t *testing.T, path string)
		wantBackups int
		wantRows    int
		wantErr     bool
	}{
		{
			name:        "fresh store is not backed up",
			setup:       func(*testing.T, string) {},
			wantBackups: 0,
		},
		{
			name:        "legacy store is backed up before migrating",
			setup:       func(t *testing.T, path string) { execOn(t, path, legacySchema) },
			wantBackups: 1,
			wantRows:    2,
		},
		{
			name: "newer schema is rejected",
			setup: func(t *testing.T, path string) {
				execOn(t, path, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "store.db")
			tt.setup(t, path)

			s, err := New(path, nil)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.NoError(t, s.Close())

			// a second open should be a no-op
			s, err = New(path, nil)
			assert.NoError(t, err)
			defer func() { _ = s.Close() }()

			version, err := s.userVersion()
			assert.NoError(t, err)
			assert.Equal(t, schemaVersion, version)

			backups, err := filepath.Glob(filepath.Join(filepath.Dir(path), backupDirName, "*.bak"))
			assert.NoError(t, err)
			assert.Equal(t, tt.wantBackups, len(backups))
			if tt.wantBackups > 0 {
				assert.Equal(t, tt.wantRows, countRows(t, backups[0]))
				assert.Equal(t, tt.wantRows, countRows(t, path))
			}
		})
	}
}
