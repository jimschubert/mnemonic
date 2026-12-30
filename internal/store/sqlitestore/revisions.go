package sqlitestore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jimschubert/mnemonic/internal/store"
)

var _ store.Journal = (*SQLiteStore)(nil)

// querier is implemented by both sql.DB and sql.Tx.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Apply writes an op and its revisions in one transaction.
func (s *SQLiteStore) Apply(op *store.Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inTx(func(tx *sql.Tx) error { return applyOp(tx, op) })
}

func (s *SQLiteStore) History(id string, limit int) ([]store.Revision, error) {
	if limit <= 0 {
		limit = -1 // no limit in sqlite
	}
	return queryRevisions(s.db, `WHERE ? IN ('', entry_id) ORDER BY seq DESC LIMIT ?`, id, limit)
}

func (s *SQLiteStore) Undo(opID string, force bool) (*store.Op, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var undo *store.Op
	err := s.inTx(func(tx *sql.Tx) error {
		revs, err := queryRevisions(tx, `WHERE op_id = ? ORDER BY seq`, opID)
		if err != nil {
			return err
		}
		undo, err = store.UndoOp(opID, revs, lookupIn(tx), force)
		if err != nil {
			return err
		}
		return applyOp(tx, undo)
	})
	if err != nil {
		return nil, err
	}
	return undo, nil
}

func (s *SQLiteStore) PurgeHistory() (store.PurgeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var result store.PurgeResult
	var lastSeq int64
	if err := s.db.QueryRow(`SELECT COALESCE(max(seq), 0) FROM revisions`).Scan(&lastSeq); err != nil {
		return result, fmt.Errorf("reading history: %w", err)
	}
	if lastSeq == 0 {
		return result, nil
	}

	dest := BackupPath(s.path, "pre-purge", time.Now())
	if err := vacuumInto(s.db, dest); err != nil {
		return result, fmt.Errorf("backing up store before purge: %w", err)
	}
	result.Backups = []string{dest}

	// only remove what the backup has, in case another process wrote more since
	res, err := s.db.Exec(`DELETE FROM revisions WHERE seq <= ?`, lastSeq)
	if err != nil {
		return result, fmt.Errorf("purging history: %w", err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return result, fmt.Errorf("counting purged history: %w", err)
	}
	result.Removed = int(removed)

	// deleted text is still readable in free pages and the wal until both are rewritten
	for _, stmt := range []string{`VACUUM`, `PRAGMA wal_checkpoint(TRUNCATE)`} {
		if _, err := s.db.Exec(stmt); err != nil {
			return result, fmt.Errorf("history was purged, but clearing leftover text failed: %w", err)
		}
	}
	return result, nil
}

func (s *SQLiteStore) inTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("rolling back: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}
	return nil
}

func applyOp(tx *sql.Tx, op *store.Op) error {
	if err := op.Prepare(); err != nil {
		return err
	}
	for _, entry := range op.Puts {
		// reads do this as well, so revisions need to match what is read back
		entry.Tags = sanitizeTags(entry.Tags)
	}
	revs, err := op.Revisions(lookupIn(tx), time.Now())
	if err != nil {
		return err
	}
	for _, entry := range op.Puts {
		if err := putEntry(tx, entry); err != nil {
			return err
		}
	}
	for _, id := range op.Deletes {
		if _, err := tx.Exec(`DELETE FROM entries WHERE id = ?`, id); err != nil {
			return fmt.Errorf("deleting entry %q: %w", id, err)
		}
	}
	for _, rev := range revs {
		if err := insertRevision(tx, rev); err != nil {
			return fmt.Errorf("recording revision for %q: %w", rev.EntryID, err)
		}
	}
	return nil
}

func putEntry(tx *sql.Tx, entry *store.Entry) error {
	tags, err := json.Marshal(entry.Tags)
	if err != nil {
		return fmt.Errorf("encoding tags for entry %q: %w", entry.ID, err)
	}

	_, err = tx.Exec(`
		INSERT INTO entries (
			id, content, tags, category, scope, score, hit_count, last_hit, created, source
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			content = excluded.content,
			tags = excluded.tags,
			category = excluded.category,
			scope = excluded.scope,
			score = excluded.score,
			hit_count = excluded.hit_count,
			last_hit = excluded.last_hit,
			created = excluded.created,
			source = excluded.source
	`,
		entry.ID,
		entry.Content,
		string(tags),
		entry.Category,
		entry.Scope,
		entry.Score,
		entry.HitCount,
		entry.LastHit,
		entry.Created,
		entry.Source,
	)
	if err != nil {
		return fmt.Errorf("upserting entry %q: %w", entry.ID, err)
	}
	return nil
}

func insertRevision(tx *sql.Tx, rev store.Revision) error {
	before, err := encodeSnapshot(rev.Before)
	if err != nil {
		return err
	}
	after, err := encodeSnapshot(rev.After)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO revisions (op_id, kind, entry_id, created, before_entry, after_entry)
		VALUES (?, ?, ?, ?, ?, ?)
	`, rev.OpID, string(rev.Kind), rev.EntryID, rev.Created, before, after)
	return err
}

func queryRevisions(q querier, clause string, args ...any) ([]store.Revision, error) {
	rows, err := q.Query(`SELECT op_id, kind, entry_id, created, before_entry, after_entry FROM revisions `+clause, args...)
	if err != nil {
		return nil, fmt.Errorf("querying revisions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var revs []store.Revision
	for rows.Next() {
		var rev store.Revision
		var before, after sql.NullString
		if err := rows.Scan(&rev.OpID, &rev.Kind, &rev.EntryID, &rev.Created, &before, &after); err != nil {
			return nil, fmt.Errorf("reading revision: %w", err)
		}
		if rev.Before, err = decodeSnapshot(before); err != nil {
			return nil, err
		}
		if rev.After, err = decodeSnapshot(after); err != nil {
			return nil, err
		}
		revs = append(revs, rev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating revisions: %w", err)
	}
	return revs, nil
}

func encodeSnapshot(entry *store.Entry) (sql.NullString, error) {
	if entry == nil {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encoding snapshot of %q: %w", entry.ID, err)
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

func decodeSnapshot(raw sql.NullString) (*store.Entry, error) {
	if !raw.Valid {
		return nil, nil
	}
	var entry store.Entry
	if err := json.Unmarshal([]byte(raw.String), &entry); err != nil {
		return nil, fmt.Errorf("decoding snapshot: %w", err)
	}
	return &entry, nil
}

func lookupIn(q querier) store.Lookup {
	return func(want store.Entry) (*store.Entry, error) {
		entry, err := getEntry(q, want.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return entry, err
	}
}

// getEntry returns sql.ErrNoRows when id doesn't exist.
func getEntry(q querier, id string) (*store.Entry, error) {
	entry, err := scanEntry(q.QueryRow(`
		SELECT id, content, tags, category, scope, score, hit_count, last_hit, created, source
		FROM entries
		WHERE id = ?
	`, id))
	if err != nil {
		return nil, err
	}
	return &entry, nil
}
