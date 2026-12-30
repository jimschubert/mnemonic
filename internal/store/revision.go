package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrConflict is returned when undo would overwrite a later change.
var ErrConflict = errors.New("changed since this operation")

// OpKind describes why entries changed.
type OpKind string

const (
	OpUpsert  OpKind = "upsert"
	OpDelete  OpKind = "delete"
	OpPromote OpKind = "promote"
	OpMerge   OpKind = "merge"
	OpDedup   OpKind = "dedup"
	OpCompact OpKind = "compact"
	OpAssign  OpKind = "assign"
	OpUndo    OpKind = "undo"
)

// Op is a set of entry changes which are applied (and undone) together.
type Op struct {
	ID      string   `json:"id"`
	Kind    OpKind   `json:"kind"`
	Puts    []*Entry `json:"puts,omitempty"`
	Deletes []string `json:"deletes,omitempty"`
}

// Revision is the before/after of one entry in an Op. Before is nil for new entries, After is nil for deleted ones.
type Revision struct {
	OpID    string    `json:"op_id"`
	Kind    OpKind    `json:"kind"`
	EntryID string    `json:"entry_id"`
	Created time.Time `json:"created"`
	Before  *Entry    `json:"before,omitempty"`
	After   *Entry    `json:"after,omitempty"`
}

// PurgeResult reports how many revisions were removed, and where they were backed up.
type PurgeResult struct {
	Removed int      `json:"removed"`
	Backups []string `json:"backups,omitempty"`
}

// Journal is implemented by stores which record revisions. Hits and scoring are not recorded.
type Journal interface {
	Apply(op *Op) error
	// History returns revisions, newest first. An empty id returns all entries, limit <= 0 returns everything.
	History(id string, limit int) ([]Revision, error)
	// Undo reverts an op and returns the op which did so. It fails with ErrConflict if an entry changed, unless forced.
	Undo(opID string, force bool) (*Op, error)
	// PurgeHistory backs up all revisions, then removes them.
	PurgeHistory() (PurgeResult, error)
}

// Lookup finds the stored version of an entry, or nil if there isn't one.
type Lookup func(want Entry) (*Entry, error)

// NewID generates a random id for entries and ops.
func NewID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating ID: %w", err)
	}
	return fmt.Sprintf("%x", b), nil
}

// Prepare validates the op and fills in defaults. Stores call this before applying.
func (op *Op) Prepare() error {
	if op.ID == "" {
		id, err := NewID()
		if err != nil {
			return err
		}
		op.ID = id
	}
	// other kinds rewrite existing entries, where a score of 0 is valid and the category was already accepted
	incoming := op.Kind == OpUpsert || op.Kind == OpDedup
	for _, entry := range op.Puts {
		if entry == nil {
			return errors.New("entry is required")
		}
		if incoming && !IsAllowedCategory(entry.Category) {
			return fmt.Errorf("category %q is not allowed; must be one of %v", entry.Category, AllowedCategories())
		}
		if entry.ID == "" {
			id, err := NewID()
			if err != nil {
				return err
			}
			entry.ID = id
		}
		if entry.Scope == "" {
			entry.Scope = ScopeGlobal.String()
		}
		if incoming && entry.Score == 0 {
			entry.Score = 1.0
		}
		if entry.Created.IsZero() {
			entry.Created = time.Now()
		}
	}
	return nil
}

// Revisions captures what op is about to change. Call before writing anything.
func (op *Op) Revisions(lookup Lookup, now time.Time) ([]Revision, error) {
	revs := make([]Revision, 0, len(op.Puts)+len(op.Deletes))
	add := func(want Entry, after *Entry) error {
		before, err := lookup(want)
		if err != nil {
			return err
		}
		if before == nil && after == nil {
			return nil
		}
		revs = append(revs, Revision{OpID: op.ID, Kind: op.Kind, EntryID: want.ID, Created: now, Before: before, After: after})
		return nil
	}
	for _, entry := range op.Puts {
		if err := add(*entry, new(*entry)); err != nil {
			return nil, err
		}
	}
	for _, id := range op.Deletes {
		if err := add(Entry{ID: id}, nil); err != nil {
			return nil, err
		}
	}
	// a lone score or hit change isn't worth a revision (e.g. re-importing the same entries)
	if len(revs) == 1 && sameEntry(revs[0].Before, revs[0].After) {
		return nil, nil
	}
	return revs, nil
}

// UndoOp builds the op which reverts revs, given oldest first.
func UndoOp(opID string, revs []Revision, lookup Lookup, force bool) (*Op, error) {
	if len(revs) == 0 {
		return nil, fmt.Errorf("operation %q not found", opID)
	}

	// an op can touch an entry more than once, so go from its last state back to its first
	var ids []string
	first, last := map[string]Revision{}, map[string]Revision{}
	for _, rev := range revs {
		if _, ok := first[rev.EntryID]; !ok {
			first[rev.EntryID] = rev
			ids = append(ids, rev.EntryID)
		}
		last[rev.EntryID] = rev
	}

	op := &Op{Kind: OpUndo}
	var conflicts []string
	for _, id := range ids {
		want := Entry{ID: id}
		if after := last[id].After; after != nil {
			want = *after
		}
		current, err := lookup(want)
		if err != nil {
			return nil, err
		}
		if !sameEntry(current, last[id].After) {
			conflicts = append(conflicts, id)
		}
		if before := first[id].Before; before != nil {
			op.Puts = append(op.Puts, new(*before))
		} else if current != nil {
			op.Deletes = append(op.Deletes, id)
		}
	}
	if len(conflicts) > 0 && !force {
		return nil, fmt.Errorf("%s %w; use --force to overwrite", strings.Join(conflicts, ", "), ErrConflict)
	}
	return op, nil
}

// sameEntry ignores score and hits, since those change on every read.
func sameEntry(a, b *Entry) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Content == b.Content &&
		a.Category == b.Category &&
		a.Scope == b.Scope &&
		a.Source == b.Source &&
		slices.Equal(a.Tags, b.Tags)
}
