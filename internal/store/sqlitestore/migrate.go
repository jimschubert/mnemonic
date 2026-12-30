package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// schemaVersion comes from PRAGMA user_version; unversioned databases report 0.
const schemaVersion = 2

// baselineSchema is the v1 layout and is idempotent for legacy databases.
const baselineSchema = `
		CREATE TABLE IF NOT EXISTS entries (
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
		CREATE INDEX IF NOT EXISTS idx_entries_category ON entries(category);
		CREATE INDEX IF NOT EXISTS idx_entries_scope ON entries(scope);
	`

// migrations is keyed by target version; keep steps additive for older binaries.
var migrations = map[int][]string{
	2: {
		// before_entry is null for new entries, after_entry is null for deleted ones
		`CREATE TABLE revisions (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			op_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			entry_id TEXT NOT NULL,
			created TIMESTAMP NOT NULL,
			before_entry TEXT,
			after_entry TEXT
		)`,
		`CREATE INDEX idx_revisions_op_id ON revisions(op_id)`,
		`CREATE INDEX idx_revisions_entry_id ON revisions(entry_id)`,
	},
}

// migrate brings the schema to schemaVersion, backing up existing data first.
func (s *SQLiteStore) migrate(path string) error {
	current, err := s.userVersion()
	if err != nil {
		return err
	}
	if current > schemaVersion {
		return fmt.Errorf("store schema version %d is newer than supported version %d; upgrade mnemonic",
			current, schemaVersion)
	}
	if current == schemaVersion {
		return nil
	}

	hasData, err := s.hasEntriesTable()
	if err != nil {
		return err
	}
	if hasData {
		dest := BackupPath(path, fmt.Sprintf("v%d", current), time.Now())
		if err := vacuumInto(s.db, dest); err != nil {
			return fmt.Errorf("backing up store before migration: %w", err)
		}
		s.logger.Info("backed up sqlite store before migration", "path", dest, "from", current, "to", schemaVersion)
	}

	return s.applyMigrations(current)
}

func (s *SQLiteStore) applyMigrations(from int) error {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("getting connection for migration: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// take an immediate lock so another process can't write during the schema change
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("starting migration: %w", err)
	}
	if err := runMigrationSteps(ctx, conn, from); err != nil {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		return fmt.Errorf("migrating schema from v%d to v%d: %w", from, schemaVersion, err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		return fmt.Errorf("committing migration: %w", err)
	}
	return nil
}

func runMigrationSteps(ctx context.Context, conn *sql.Conn, from int) error {
	if _, err := conn.ExecContext(ctx, baselineSchema); err != nil {
		return err
	}
	for v := from + 1; v <= schemaVersion; v++ {
		for _, stmt := range migrations[v] {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}
	// user_version is transactional, so it commits with the schema change
	_, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
	return err
}

func (s *SQLiteStore) userVersion() (int, error) {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	return version, nil
}

func (s *SQLiteStore) hasEntriesTable() (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'entries'`).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("checking for entries table: %w", err)
	}
	return count > 0, nil
}
