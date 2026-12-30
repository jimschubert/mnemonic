package controller

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
	"github.com/jimschubert/mnemonic/internal/index"
	"github.com/jimschubert/mnemonic/internal/store"
	"github.com/jimschubert/mnemonic/internal/store/sqlitestore"
)

func TestUndo_RestoresEntriesAndIndex(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		change   func(t *testing.T, mc *MemoryController, idx *mockIndexManager)
		wantKind store.OpKind
	}{
		{
			name: "merge",
			change: func(t *testing.T, mc *MemoryController, idx *mockIndexManager) {
				assert.NoError(t, mc.Merge("a", "b"))
				_, ok := idx.LookupVector("b")
				assert.False(t, ok)
			},
			wantKind: store.OpMerge,
		},
		{
			name: "dedup",
			change: func(t *testing.T, mc *MemoryController, idx *mockIndexManager) {
				idx.results = []index.SearchResult{{ID: "a", Distance: 0}}
				entry := &store.Entry{Content: "first", Category: "domain", Scope: "global", Tags: []string{"new"}}
				assert.NoError(t, mc.Upsert(entry))
				assert.Equal(t, "a", entry.ID)
			},
			wantKind: store.OpDedup,
		},
		{
			name: "compact run",
			change: func(t *testing.T, mc *MemoryController, idx *mockIndexManager) {
				for _, id := range []string{"a", "b"} {
					entry, err := mc.Get(id)
					assert.NoError(t, err)
					entry.Content = "short " + id
					assert.NoError(t, mc.Compact("run", entry))
				}
			},
			wantKind: store.OpCompact,
		},
		{
			name: "delete",
			change: func(t *testing.T, mc *MemoryController, idx *mockIndexManager) {
				assert.NoError(t, mc.Delete("b"))
			},
			wantKind: store.OpDelete,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			idx := newMockIndexManager()
			st, err := sqlitestore.New(filepath.Join(dir, "store.db"), nil, sqlitestore.WithAutoHitCounting(false))
			assert.NoError(t, err)
			mc, err := New(testConfig(),
				WithStore(st),
				WithEmbedder(&mockEmbedder{available: true, dim: 4}),
				WithIndexManager(idx),
				WithMnemonicDir(dir),
				WithLogger(testLogger()),
			)
			assert.NoError(t, err)
			defer func() { _ = mc.Close() }()

			want := map[string]string{"a": "first", "b": "second"}
			for id, text := range want {
				assert.NoError(t, mc.Save(&store.Entry{ID: id, Content: text, Category: "domain", Scope: "global"}))
			}

			tt.change(t, mc, idx)
			revs, err := mc.History("", 1)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantKind, revs[0].Kind)

			_, err = mc.Undo(revs[0].OpID, false)
			assert.NoError(t, err)
			for id, text := range want {
				entry, err := mc.Get(id)
				assert.NoError(t, err)
				assert.Equal(t, text, entry.Content)
				assert.Equal(t, 0, len(entry.Tags))
				_, ok := idx.LookupVector(id)
				assert.True(t, ok)
			}
		})
	}
}
