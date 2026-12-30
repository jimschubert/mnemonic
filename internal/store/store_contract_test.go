package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"
	"github.com/jimschubert/mnemonic/internal/store"
	"github.com/jimschubert/mnemonic/internal/store/sqlitestore"
	"github.com/jimschubert/mnemonic/internal/store/yamlstore"
)

type storeFactory func(t *testing.T) (store.Store, func())

func TestStoreContract(t *testing.T) {
	tests := []struct {
		name    string
		factory storeFactory
	}{
		{
			name: "yamlstore",
			factory: func(t *testing.T) (store.Store, func()) {
				t.Helper()
				scopeDirs := map[store.Scope]string{
					store.ScopeGlobal: filepath.Join(t.TempDir(), "global"),
					"project":         filepath.Join(t.TempDir(), "project"),
				}
				ys, err := yamlstore.New(scopeDirs, nil, yamlstore.WithAutoHitCounting(false))
				assert.NoError(t, err)
				return ys, func() {
					assert.NoError(t, ys.Close())
				}
			},
		},
		{
			name: "sqlitestore",
			factory: func(t *testing.T) (store.Store, func()) {
				t.Helper()
				s, err := sqlitestore.New(filepath.Join(t.TempDir(), "contract.db"), nil, sqlitestore.WithAutoHitCounting(false))
				assert.NoError(t, err)
				return s, func() {
					assert.NoError(t, s.Close())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runStoreContract(t, tt.factory)
			runJournalContract(t, tt.factory)
		})
	}
}

func runStoreContract(t *testing.T, factory storeFactory) {
	t.Helper()

	t.Run("upsert and get", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)

		entry := store.Entry{
			ID:       "syntax-1",
			Content:  "wrap errors with context",
			Tags:     []string{"go", "errors"},
			Category: "syntax",
			Scope:    "global",
			Score:    0.8,
			Created:  time.Now().Add(-1 * time.Hour),
			Source:   "test",
		}
		assert.NoError(t, s.Upsert(&entry))

		got, err := s.Get("syntax-1")
		assert.NoError(t, err)
		assert.Equal(t, entry.ID, got.ID)
		assert.Equal(t, entry.Content, got.Content)
		assert.Equal(t, entry.Category, got.Category)
		assert.Equal(t, entry.Scope, got.Scope)
		assert.Equal(t, entry.Tags, got.Tags)
		assert.Equal(t, entry.Score, got.Score)
		assert.True(t, got.Created.Sub(entry.Created) < time.Minute)
	})

	t.Run("all filters by scope", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		all, err := s.All(nil)
		assert.NoError(t, err)
		assert.Equal(t, 3, len(all))

		globalOnly, err := s.All([]store.Scope{store.ScopeGlobal})
		assert.NoError(t, err)
		assert.Equal(t, 2, len(globalOnly))

		projectOnly, err := s.All([]store.Scope{"project"})
		assert.NoError(t, err)
		assert.Equal(t, 1, len(projectOnly))
	})

	t.Run("list heads sorted by mandatory flags", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		heads, err := s.ListHeads(nil)
		assert.NoError(t, err)
		assert.Equal(t, 2, len(heads))
		assert.Equal(t, "avoidance", heads[0].Name)
		assert.Equal(t, "syntax", heads[1].Name)
		assert.True(t, heads[0].Mandatory)
		assert.False(t, heads[1].Mandatory)
	})

	t.Run("query matches tags case-insensitively with AND semantics", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		hits, err := s.Query("", []string{"GO", "errors"})
		assert.NoError(t, err)
		assert.Equal(t, 1, len(hits))
		assert.Equal(t, "syntax-1", hits[0].ID)

		hits, err = s.Query("syntax", []string{"go"})
		assert.NoError(t, err)
		assert.Equal(t, 2, len(hits))
	})

	t.Run("weighted sort ordering is deterministic", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		hits, err := s.Query("syntax", []string{"go"})
		assert.NoError(t, err)
		assert.Equal(t, 2, len(hits))
		assert.Equal(t, "syntax-1", hits[0].ID)
		assert.Equal(t, "syntax-2", hits[1].ID)

		allByCategory, err := s.AllByCategory("syntax", 0, nil)
		assert.NoError(t, err)
		assert.Equal(t, 2, len(allByCategory))
		assert.Equal(t, "syntax-1", allByCategory[0].ID)
		assert.Equal(t, "syntax-2", allByCategory[1].ID)

		queryByCategory, err := s.QueryByCategory("syntax", "go", 0, nil)
		assert.NoError(t, err)
		assert.Equal(t, 2, len(queryByCategory))
		assert.Equal(t, "syntax-1", queryByCategory[0].ID)
		assert.Equal(t, "syntax-2", queryByCategory[1].ID)
	})

	t.Run("score updates and clamps to zero", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		assert.NoError(t, s.Score("syntax-2", -9.0))
		entry, err := s.Get("syntax-2")
		assert.NoError(t, err)
		assert.Equal(t, 0.0, entry.Score)
	})

	t.Run("delete removes entry", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		assert.NoError(t, s.Delete("avoid-1"))
		_, err := s.Get("avoid-1")
		assert.Error(t, err)
	})

	t.Run("promote moves scope", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)

		assert.NoError(t, s.Promote("syntax-1", "project"))

		globalOnly, err := s.All([]store.Scope{store.ScopeGlobal})
		assert.NoError(t, err)
		assert.Equal(t, 1, len(globalOnly))

		projectOnly, err := s.All([]store.Scope{"project"})
		assert.NoError(t, err)
		assert.Equal(t, 2, len(projectOnly))

		moved, err := s.Get("syntax-1")
		assert.NoError(t, err)
		assert.Equal(t, "project", moved.Scope)
	})
}

// runJournalContract covers what undo restores, and when it refuses.
func runJournalContract(t *testing.T, factory storeFactory) {
	t.Helper()

	mergeOp := func() *store.Op {
		return &store.Op{
			Kind: store.OpMerge,
			Puts: []*store.Entry{{
				ID:       "syntax-1",
				Content:  "merged",
				Tags:     []string{"go", "errors", "style"},
				Category: "syntax",
				Scope:    "global",
				Score:    3.0,
				HitCount: 7,
				Created:  time.Now(),
			}},
			Deletes: []string{"syntax-2"},
		}
	}
	upsertOp := func(id, content string) *store.Op {
		return &store.Op{
			Kind: store.OpUpsert,
			Puts: []*store.Entry{{ID: id, Content: content, Category: "syntax", Scope: "global"}},
		}
	}

	tests := []struct {
		name     string
		op       *store.Op
		after    func(t *testing.T, s store.Store)
		force    bool
		wantErr  error
		wantRevs int
	}{
		{
			name:     "merge restores both entries",
			op:       mergeOp(),
			wantRevs: 2,
		},
		{
			name:     "new entry is removed",
			op:       upsertOp("syntax-3", "new"),
			wantRevs: 1,
		},
		{
			name: "category change moves the entry back",
			op: &store.Op{
				Kind: store.OpUpsert,
				Puts: []*store.Entry{{ID: "avoid-1", Content: "moved", Category: "domain", Scope: "project"}},
			},
			wantRevs: 1,
		},
		{
			name: "scoring afterwards is not a conflict",
			op:   mergeOp(),
			after: func(t *testing.T, s store.Store) {
				assert.NoError(t, s.Score("syntax-1", 0.5))
			},
			wantRevs: 2,
		},
		{
			name: "later edit is a conflict",
			op:   mergeOp(),
			after: func(t *testing.T, s store.Store) {
				assert.NoError(t, s.Upsert(upsertOp("syntax-1", "edited").Puts[0]))
			},
			wantErr:  store.ErrConflict,
			wantRevs: 2,
		},
		{
			name: "later edit can be forced",
			op:   mergeOp(),
			after: func(t *testing.T, s store.Store) {
				assert.NoError(t, s.Upsert(upsertOp("syntax-1", "edited").Puts[0]))
			},
			force:    true,
			wantRevs: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, cleanup := factory(t)
			t.Cleanup(cleanup)
			seedEntries(t, s)
			journal := s.(store.Journal)
			before := snapshot(t, s)

			assert.NoError(t, journal.Apply(tt.op))
			recorded, err := journal.History("", tt.wantRevs)
			assert.NoError(t, err)
			for _, rev := range recorded {
				assert.Equal(t, tt.op.ID, rev.OpID)
			}
			if tt.after != nil {
				tt.after(t, s)
			}
			changed := snapshot(t, s)

			undo, err := journal.Undo(tt.op.ID, tt.force)
			if tt.wantErr != nil {
				assert.IsError(t, err, tt.wantErr)
				assert.Equal(t, changed, snapshot(t, s))
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, before, snapshot(t, s))

			// undoing the undo is a redo
			_, err = journal.Undo(undo.ID, false)
			assert.NoError(t, err)
			assert.Equal(t, content(changed), content(snapshot(t, s)))
		})
	}

	t.Run("unknown op returns an error", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		_, err := s.(store.Journal).Undo("missing", false)
		assert.Error(t, err)
	})

	t.Run("saving an unchanged entry is not recorded", func(t *testing.T) {
		s, cleanup := factory(t)
		t.Cleanup(cleanup)
		seedEntries(t, s)
		seedEntries(t, s)
		revs, err := s.(store.Journal).History("", 0)
		assert.NoError(t, err)
		assert.Equal(t, 3, len(revs))
	})
}

// snapshot normalizes times, which lose their monotonic clock and zone once stored.
func snapshot(t *testing.T, s store.Store) map[string]store.Entry {
	t.Helper()
	entries, err := s.All(nil)
	assert.NoError(t, err)
	out := make(map[string]store.Entry, len(entries))
	for _, e := range entries {
		e.Created = e.Created.Round(0).UTC()
		e.LastHit = e.LastHit.Round(0).UTC()
		out[e.ID] = e
	}
	assert.Equal(t, len(entries), len(out))
	return out
}

func content(entries map[string]store.Entry) map[string]string {
	out := make(map[string]string, len(entries))
	for id, e := range entries {
		out[id] = e.Scope + "/" + e.Category + ": " + e.Content
	}
	return out
}

func seedEntries(t *testing.T, s store.Store) {
	t.Helper()

	entries := []store.Entry{
		{
			ID:       "syntax-1",
			Content:  "use wrapped go errors",
			Tags:     []string{"go", "errors"},
			Category: "syntax",
			Scope:    "global",
			Score:    2.0,
			Created:  time.Now().Add(-2 * time.Hour),
			Source:   "test",
		},
		{
			ID:       "syntax-2",
			Content:  "prefer small functions",
			Tags:     []string{"go", "style"},
			Category: "syntax",
			Scope:    "project",
			Score:    1.0,
			Created:  time.Now().Add(-1 * time.Hour),
			Source:   "test",
		},
		{
			ID:       "avoid-1",
			Content:  "avoid command injection from untrusted strings",
			Tags:     []string{"security", "shell"},
			Category: "avoidance",
			Scope:    "global",
			Score:    1.5,
			Created:  time.Now().Add(-3 * time.Hour),
			Source:   "test",
		},
	}

	for i := range entries {
		assert.NoError(t, s.Upsert(&entries[i]))
	}
}
