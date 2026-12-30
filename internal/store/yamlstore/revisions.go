package yamlstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jimschubert/mnemonic/internal/store"
)

const (
	historyDirName  = ".history"
	historyFileName = "revisions.jsonl"
)

var _ store.Journal = (*YAMLStore)(nil)

// fileKey identifies one category file.
type fileKey struct {
	scope    store.Scope
	category string
}

// Apply writes an op and its revisions, putting everything back if any file fails to write.
func (s *YAMLStore) Apply(op *store.Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apply(op)
}

func (s *YAMLStore) History(id string, limit int) ([]store.Revision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	revs, err := s.revisions(func(rev store.Revision) bool { return id == "" || rev.EntryID == id })
	if err != nil {
		return nil, err
	}
	slices.Reverse(revs)
	if limit > 0 && len(revs) > limit {
		revs = revs[:limit]
	}
	return revs, nil
}

func (s *YAMLStore) Undo(opID string, force bool) (*store.Op, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	revs, err := s.revisions(func(rev store.Revision) bool { return rev.OpID == opID })
	if err != nil {
		return nil, err
	}
	undo, err := store.UndoOp(opID, revs, s.lookup, force)
	if err != nil {
		return nil, err
	}
	if err := s.apply(undo); err != nil {
		return nil, err
	}
	return undo, nil
}

// PurgeHistory moves each scope's history into .history/backups.
func (s *YAMLStore) PurgeHistory() (store.PurgeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var result store.PurgeResult
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	for _, scope := range s.scopesForQuery(nil) {
		revs, err := s.readRevisions(scope)
		if err != nil {
			return result, err
		}
		if len(revs) == 0 {
			continue
		}
		dir := filepath.Join(s.historyDir(scope), "backups")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return result, fmt.Errorf("creating backup directory: %w", err)
		}
		dest := filepath.Join(dir, "revisions-"+stamp+".jsonl")
		if err := os.Rename(filepath.Join(s.historyDir(scope), historyFileName), dest); err != nil {
			return result, fmt.Errorf("backing up history for scope %q: %w", scope, err)
		}
		result.Removed += len(revs)
		result.Backups = append(result.Backups, dest)
	}
	return result, nil
}

// apply requires the caller to hold the lock.
func (s *YAMLStore) apply(op *store.Op) error {
	if err := op.Prepare(); err != nil {
		return err
	}
	for _, entry := range op.Puts {
		if _, ok := s.data[store.Scope(entry.Scope)]; !ok {
			return fmt.Errorf("scope %q is not configured", entry.Scope)
		}
		// loading does this as well, so revisions need to match what is read back
		entry.Tags = sanitizeTags(entry.Tags)
	}
	revs, err := op.Revisions(s.lookup, time.Now())
	if err != nil {
		return err
	}

	// history goes first: an extra revision after a crash is harmless, a missing one can't be undone
	undoAppend, err := s.appendRevisions(revs)
	if err != nil {
		return fmt.Errorf("recording revisions: %w", err)
	}
	if err := s.write(s.stage(op)); err != nil {
		undoAppend()
		return err
	}
	return nil
}

// stagedFile is a category's entries once an op is applied.
type stagedFile struct {
	fileKey
	entries []store.Entry
}

// stage orders files so an entry is written to its new file before it's removed from the old one.
func (s *YAMLStore) stage(op *store.Op) []*stagedFile {
	var staged []*stagedFile
	fileFor := func(key fileKey) *stagedFile {
		for _, sf := range staged {
			if sf.fileKey == key {
				return sf
			}
		}
		sf := &stagedFile{fileKey: key}
		if f := s.data[key.scope][key.category]; f != nil {
			sf.entries = slices.Clone(f.Entries)
		}
		staged = append(staged, sf)
		return sf
	}
	remove := func(key fileKey, id string) {
		sf := fileFor(key)
		sf.entries = slices.DeleteFunc(sf.entries, func(e store.Entry) bool { return e.ID == id })
	}

	for _, entry := range op.Puts {
		key := fileKey{scope: store.Scope(entry.Scope), category: entry.Category}
		sf := fileFor(key)
		if i := indexOf(sf.entries, entry.ID); i >= 0 {
			sf.entries[i] = *entry
		} else {
			sf.entries = append(sf.entries, *entry)
		}
		if from, ok := s.locate(*entry); ok && from != key {
			remove(from, entry.ID)
		}
	}
	for _, id := range op.Deletes {
		if from, ok := s.locate(store.Entry{ID: id}); ok {
			remove(from, id)
		}
	}
	return staged
}

func (s *YAMLStore) write(staged []*stagedFile) error {
	previous := make([][]store.Entry, len(staged))
	for i, sf := range staged {
		f := s.data[sf.scope][sf.category]
		if f == nil {
			f = &file{Version: 1}
			s.data[sf.scope][sf.category] = f
		}
		previous[i], f.Entries = f.Entries, sf.entries

		if err := s.persist(sf.scope, sf.category); err != nil {
			for j := i; j >= 0; j-- {
				key := staged[j].fileKey
				s.data[key.scope][key.category].Entries = previous[j]
				// the file at i was never replaced
				if j < i {
					err = errors.Join(err, s.persist(key.scope, key.category))
				}
			}
			return err
		}
	}
	return nil
}

func (s *YAMLStore) lookup(want store.Entry) (*store.Entry, error) {
	key, ok := s.locate(want)
	if !ok {
		return nil, nil
	}
	entries := s.data[key.scope][key.category].Entries
	return new(entries[indexOf(entries, want.ID)]), nil
}

// locate prefers the scope and category of want, since hand-edited files can repeat an id.
func (s *YAMLStore) locate(want store.Entry) (fileKey, bool) {
	exact := fileKey{scope: store.Scope(want.Scope), category: want.Category}
	if f := s.data[exact.scope][exact.category]; f != nil && indexOf(f.Entries, want.ID) >= 0 {
		return exact, true
	}
	for _, scope := range s.scopesForQuery(nil) {
		for category, f := range s.data[scope] {
			if indexOf(f.Entries, want.ID) >= 0 {
				return fileKey{scope: scope, category: category}, true
			}
		}
	}
	return fileKey{}, false
}

// appendRevisions returns a func which removes what was appended.
func (s *YAMLStore) appendRevisions(revs []store.Revision) (func(), error) {
	lines := map[store.Scope][]byte{}
	for _, rev := range revs {
		line, err := json.Marshal(rev)
		if err != nil {
			return nil, err
		}
		scope := s.revisionScope(rev)
		lines[scope] = append(append(lines[scope], line...), '\n')
	}

	var undos []func()
	undo := func() {
		for _, fn := range undos {
			fn()
		}
	}
	for scope, data := range lines {
		dir := s.historyDir(scope)
		if err := prepareHistoryDir(dir); err != nil {
			undo()
			return nil, err
		}
		path := filepath.Join(dir, historyFileName)
		size, err := appendFile(path, data)
		if err != nil {
			undo()
			return nil, err
		}
		undos = append(undos, func() {
			if err := os.Truncate(path, size); err != nil {
				s.logger.Warn("failed to remove unused revisions", "path", path, "err", err)
			}
		})
	}
	return undo, nil
}

// revisionScope keeps history where the entry came from, so a promoted entry's past stays in its project.
func (s *YAMLStore) revisionScope(rev store.Revision) store.Scope {
	if rev.Before != nil {
		if key, ok := s.locate(*rev.Before); ok {
			return key.scope
		}
	}
	return store.Scope(rev.After.Scope)
}

// revisions returns matching revisions from all scopes, oldest first.
func (s *YAMLStore) revisions(match func(store.Revision) bool) ([]store.Revision, error) {
	var out []store.Revision
	for _, scope := range s.scopesForQuery(nil) {
		revs, err := s.readRevisions(scope)
		if err != nil {
			return nil, err
		}
		for _, rev := range revs {
			if match(rev) {
				out = append(out, rev)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b store.Revision) int { return a.Created.Compare(b.Created) })
	return out, nil
}

func (s *YAMLStore) readRevisions(scope store.Scope) ([]store.Revision, error) {
	path := filepath.Join(s.historyDir(scope), historyFileName)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading history for scope %q: %w", scope, err)
	}
	var revs []store.Revision
	for line := range bytes.Lines(b) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rev store.Revision
		if err := json.Unmarshal(line, &rev); err != nil {
			// a crash can leave a partial line, which shouldn't block the rest
			s.logger.Warn("skipping unreadable revision", "path", path, "err", err)
			continue
		}
		revs = append(revs, rev)
	}
	return revs, nil
}

func (s *YAMLStore) historyDir(scope store.Scope) string {
	return filepath.Join(expandHome(s.dirs[scope]), historyDirName)
}

// prepareHistoryDir ignores history in git, since it keeps text which was deleted on purpose.
func prepareHistoryDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ignore := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(ignore); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(ignore, []byte("*\n"), 0o644)
}

// appendFile returns the size of the file before data was added.
func appendFile(path string, data []byte) (size int64, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()

	if size, err = f.Seek(0, io.SeekEnd); err != nil {
		return 0, err
	}
	if size > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, size-1); err != nil {
			return 0, err
		}
		if last[0] != '\n' {
			// don't join onto a partial line from a crash
			data = append([]byte{'\n'}, data...)
		}
	}
	if _, err := f.Write(data); err != nil {
		return 0, errors.Join(err, f.Truncate(size))
	}
	return size, f.Sync()
}

func indexOf(entries []store.Entry, id string) int {
	return slices.IndexFunc(entries, func(e store.Entry) bool { return e.ID == id })
}
