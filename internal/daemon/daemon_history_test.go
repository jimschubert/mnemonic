package daemon

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"
	"github.com/jimschubert/mnemonic/internal/store"
	"github.com/jimschubert/mnemonic/internal/store/sqlitestore"
)

func TestAdminHistoryHandlers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantBody   string
		wantText   string
	}{
		{
			name:       "history is newest first",
			method:     http.MethodGet,
			path:       "/api/admin/history?id=a&limit=1",
			wantStatus: http.StatusOK,
			wantBody:   `"op_id":"second"`,
			wantText:   "two",
		},
		{
			name:       "undo reverts the operation",
			method:     http.MethodPost,
			path:       "/api/admin/undo",
			body:       `{"op_id":"second"}`,
			wantStatus: http.StatusOK,
			wantBody:   `"kind":"undo"`,
			wantText:   "one",
		},
		{
			name:       "undo refuses when the entry changed since",
			method:     http.MethodPost,
			path:       "/api/admin/undo",
			body:       `{"op_id":"first"}`,
			wantStatus: http.StatusConflict,
			wantBody:   "changed since",
			wantText:   "two",
		},
		{
			name:       "purge reports the backup",
			method:     http.MethodDelete,
			path:       "/api/admin/history",
			wantStatus: http.StatusOK,
			wantBody:   "pre-purge",
			wantText:   "two",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := sqlitestore.New(filepath.Join(t.TempDir(), "store.db"), nil)
			assert.NoError(t, err)
			defer func() { _ = s.Close() }()
			for _, change := range [][2]string{{"first", "one"}, {"second", "two"}} {
				assert.NoError(t, s.Apply(&store.Op{
					ID:   change[0],
					Kind: store.OpUpsert,
					Puts: []*store.Entry{{ID: "a", Content: change[1], Category: "domain"}},
				}))
			}

			mux := http.NewServeMux()
			(&Daemon{store: s}).registerHistory(mux)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantBody)
			entry, err := s.Get("a")
			assert.NoError(t, err)
			assert.Equal(t, tt.wantText, entry.Content)
		})
	}
}
