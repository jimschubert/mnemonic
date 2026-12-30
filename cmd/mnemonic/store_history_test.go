package main

import (
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"
	"github.com/jimschubert/mnemonic/internal/store"
)

func TestPrintHistory(t *testing.T) {
	entry := func(content string) *store.Entry {
		return &store.Entry{Content: content, Scope: "global", Category: "domain", Tags: []string{"go"}}
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	revs := []store.Revision{
		{OpID: "op2", Kind: store.OpMerge, EntryID: "a", Created: created, Before: entry("old"), After: entry("new\nlines")},
		{OpID: "op2", Kind: store.OpMerge, EntryID: "b", Created: created, Before: entry("gone")},
		{OpID: "op1", Kind: store.OpUpsert, EntryID: "b", Created: created, After: entry(strings.Repeat("é", 61))},
	}

	tests := []struct {
		name string
		full bool
		want string
	}{
		{
			name: "groups by operation",
			want: "op2  merge  2026-01-02 03:04:05\n" +
				"  changed  a  new lines\n" +
				"  deleted  b  gone\n" +
				"\n" +
				"op1  upsert  2026-01-02 03:04:05\n" +
				"  added    b  " + strings.Repeat("é", 59) + "…\n",
		},
		{
			name: "full text",
			full: true,
			want: "op2  merge  2026-01-02 03:04:05\n" +
				"  changed  a\n" +
				"    before: global/domain [go]\n" +
				"      old\n" +
				"    after: global/domain [go]\n" +
				"      new\n" +
				"      lines\n" +
				"  deleted  b\n" +
				"    before: global/domain [go]\n" +
				"      gone\n" +
				"\n" +
				"op1  upsert  2026-01-02 03:04:05\n" +
				"  added    b\n" +
				"    after: global/domain [go]\n" +
				"      " + strings.Repeat("é", 61) + "\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			printHistory(&out, revs, tt.full)
			assert.Equal(t, tt.want, out.String())
		})
	}
}
