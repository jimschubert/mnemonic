package sqlitestore

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestPurgeHistory(t *testing.T) {
	t.Parallel()

	const secret = "hunter2-hunter2-hunter2"
	tests := []struct {
		name        string
		seed        bool
		wantRemoved int
		wantBackups int
	}{
		{
			name: "nothing to purge skips the backup",
		},
		{
			name:        "backs up and scrubs deleted text",
			seed:        true,
			wantRemoved: 2,
			wantBackups: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "store.db")
			s, err := New(path, nil)
			assert.NoError(t, err)
			defer func() { _ = s.Close() }()

			if tt.seed {
				entry := newEntry("a")
				entry.Content = secret
				assert.NoError(t, s.Upsert(entry))
				assert.NoError(t, s.Delete("a"))
			}

			result, err := s.PurgeHistory()
			assert.NoError(t, err)
			assert.Equal(t, tt.wantRemoved, result.Removed)
			assert.Equal(t, tt.wantBackups, len(result.Backups))

			revs, err := s.History("", 0)
			assert.NoError(t, err)
			assert.Equal(t, 0, len(revs))

			for _, backup := range result.Backups {
				saved, err := New(backup, nil)
				assert.NoError(t, err)
				revs, err := saved.History("", 0)
				assert.NoError(t, err)
				assert.Equal(t, tt.wantRemoved, len(revs))
				assert.NoError(t, saved.Close())
			}

			for _, file := range []string{path, path + "-wal"} {
				b, err := os.ReadFile(file)
				assert.NoError(t, err)
				assert.False(t, bytes.Contains(b, []byte(secret)))
			}
		})
	}
}
