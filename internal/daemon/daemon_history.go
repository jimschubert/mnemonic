package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/jimschubert/mnemonic/internal/store"
)

type adminUndoRequest struct {
	OpID  string `json:"op_id"`
	Force bool   `json:"force"`
}

func (d *Daemon) registerHistory(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/history", d.handleAdminHistory)
	mux.HandleFunc("DELETE /api/admin/history", d.handleAdminHistoryPurge)
	mux.HandleFunc("POST /api/admin/undo", d.handleAdminUndo)
}

func (d *Daemon) handleAdminHistory(w http.ResponseWriter, r *http.Request) {
	journal, ok := d.journal(w)
	if !ok {
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var err error
		if limit, err = strconv.Atoi(raw); err != nil {
			http.Error(w, "limit must be a number", http.StatusBadRequest)
			return
		}
	}

	revs, err := journal.History(r.URL.Query().Get("id"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"revisions": revs})
}

func (d *Daemon) handleAdminUndo(w http.ResponseWriter, r *http.Request) {
	journal, ok := d.journal(w)
	if !ok {
		return
	}
	var req adminUndoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decoding undo request: %v", err), http.StatusBadRequest)
		return
	}
	if req.OpID == "" {
		http.Error(w, "op_id is required", http.StatusBadRequest)
		return
	}

	op, err := journal.Undo(req.OpID, req.Force)
	if errors.Is(err, store.ErrConflict) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(op)
}

func (d *Daemon) handleAdminHistoryPurge(w http.ResponseWriter, _ *http.Request) {
	journal, ok := d.journal(w)
	if !ok {
		return
	}
	result, err := journal.PurgeHistory()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// journal writes the error response itself when the store doesn't keep history.
func (d *Daemon) journal(w http.ResponseWriter) (store.Journal, bool) {
	journal, ok := d.store.(store.Journal)
	if !ok {
		http.Error(w, "store does not keep history", http.StatusNotImplemented)
	}
	return journal, ok
}
