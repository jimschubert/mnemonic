package yamlstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
	"github.com/jimschubert/mnemonic/internal/store"
)

func newHistoryStore(t *testing.T) (*YAMLStore, string, string) {
	t.Helper()
	globalDir, projectDir := t.TempDir(), t.TempDir()
	s, err := New(map[store.Scope]string{store.ScopeGlobal: globalDir, "project": projectDir}, nil)
	assert.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	assert.NoError(t, s.Upsert(&store.Entry{ID: "a", Content: "first", Category: "domain", Scope: "project"}))
	return s, globalDir, projectDir
}

func TestApply_FailedWriteChangesNothing(t *testing.T) {
	s, globalDir, projectDir := newHistoryStore(t)
	history := filepath.Join(projectDir, historyDirName, historyFileName)
	before, err := os.ReadFile(history)
	assert.NoError(t, err)

	// a directory in place of the category file makes the rename fail
	assert.NoError(t, os.Mkdir(filepath.Join(globalDir, "syntax.yaml"), 0o755))
	err = s.Apply(&store.Op{
		Kind: store.OpMerge,
		Puts: []*store.Entry{
			{ID: "a", Content: "changed", Category: "domain", Scope: "project"},
			{ID: "b", Content: "second", Category: "syntax", Scope: "global"},
		},
	})
	assert.Error(t, err)

	after, err := os.ReadFile(history)
	assert.NoError(t, err)
	assert.Equal(t, string(before), string(after))

	saved, err := readCategoryFile(filepath.Join(projectDir, "domain.yaml"))
	assert.NoError(t, err)
	for _, entries := range [][]store.Entry{saved.Entries, s.allEntries(nil), s.allEntries([]store.Scope{"project"})} {
		for _, entry := range entries {
			assert.Equal(t, "first", entry.Content)
		}
	}
	assert.Equal(t, 1, len(saved.Entries))
}

func TestHistory_PartialLineIsSkipped(t *testing.T) {
	s, _, projectDir := newHistoryStore(t)
	path := filepath.Join(projectDir, historyDirName, historyFileName)
	_, err := appendFile(path, []byte(`{"op_id":"par`))
	assert.NoError(t, err)

	assert.NoError(t, s.Delete("a"))
	revs, err := s.History("a", 0)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(revs))
	assert.Equal(t, store.OpDelete, revs[0].Kind)
}

func TestPurgeHistory(t *testing.T) {
	s, globalDir, projectDir := newHistoryStore(t)
	assert.NoError(t, s.Promote("a", store.ScopeGlobal))

	// promoted from project, so nothing about it is kept in global
	_, err := os.Stat(filepath.Join(globalDir, historyDirName))
	assert.IsError(t, err, os.ErrNotExist)
	ignore, err := os.ReadFile(filepath.Join(projectDir, historyDirName, ".gitignore"))
	assert.NoError(t, err)
	assert.Equal(t, "*\n", string(ignore))

	result, err := s.PurgeHistory()
	assert.NoError(t, err)
	assert.Equal(t, 2, result.Removed)
	assert.Equal(t, 1, len(result.Backups))
	_, err = os.Stat(result.Backups[0])
	assert.NoError(t, err)

	revs, err := s.History("", 0)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(revs))
}
