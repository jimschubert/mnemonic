package store

import (
	"fmt"
	"slices"
)

// MergeOp keeps the text of keepID, combines metadata from both entries, and deletes deleteID.
func MergeOp(s Store, keepID, deleteID string) (*Op, error) {
	if keepID == deleteID {
		return nil, fmt.Errorf("can't merge entry %q into itself", keepID)
	}
	keep, err := s.Get(keepID)
	if err != nil {
		return nil, fmt.Errorf("getting kept entry %q: %w", keepID, err)
	}
	del, err := s.Get(deleteID)
	if err != nil {
		return nil, fmt.Errorf("getting deleted entry %q: %w", deleteID, err)
	}

	// TODO: rather than keeping one content and deleting the other, is there value in merging the text?
	merged := *keep
	merged.Tags = slices.Clone(keep.Tags)
	for _, tag := range del.Tags {
		if !slices.Contains(merged.Tags, tag) {
			merged.Tags = append(merged.Tags, tag)
		}
	}
	merged.Score = max(keep.Score, del.Score)
	merged.HitCount += del.HitCount
	if del.LastHit.After(keep.LastHit) {
		merged.LastHit = del.LastHit
	}

	return &Op{Kind: OpMerge, Puts: []*Entry{&merged}, Deletes: []string{deleteID}}, nil
}

// ApplyTo applies op to s. Stores without a Journal get the same changes, but can't undo them.
func ApplyTo(s Store, op *Op) error {
	if j, ok := s.(interface{ Apply(*Op) error }); ok {
		return j.Apply(op)
	}
	for _, entry := range op.Puts {
		if err := s.Upsert(entry); err != nil {
			return err
		}
	}
	for _, id := range op.Deletes {
		if err := s.Delete(id); err != nil {
			return err
		}
	}
	return nil
}
