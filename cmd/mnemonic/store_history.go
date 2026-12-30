package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jimschubert/mnemonic/internal/config"
	"github.com/jimschubert/mnemonic/internal/store"
)

type HistoryCmd struct {
	List  HistoryListCmd  `cmd:"" default:"withargs" help:"Show changes to entries, newest first (default)"`
	Purge HistoryPurgeCmd `cmd:"" help:"Back up all history, then remove it"`
}

type HistoryListCmd struct {
	journalFlags
	ID    string `arg:"" optional:"" help:"Only show changes to this entry, with full text"`
	Limit int    `short:"n" default:"20" help:"Maximum number of changes to show (0 for all)"`
	JSON  bool   `name:"json" help:"Output as JSON"`
}

//goland:noinspection GoUnhandledErrorResult
func (c *HistoryListCmd) Run(_ *slog.Logger, conf config.Config) error {
	backend, err := c.open(conf)
	if err != nil {
		return err
	}
	defer func() { _ = backend.Close() }()

	revs, err := backend.History(c.ID, c.Limit)
	if err != nil {
		return fmt.Errorf("reading history: %w", err)
	}
	if c.JSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(append([]store.Revision{}, revs...))
	}
	if len(revs) == 0 {
		fmt.Println("No history found")
		return nil
	}
	printHistory(os.Stdout, revs, c.ID != "")
	return nil
}

type HistoryPurgeCmd struct {
	journalFlags
}

func (c *HistoryPurgeCmd) Run(_ *slog.Logger, conf config.Config) error {
	backend, err := c.open(conf)
	if err != nil {
		return err
	}
	defer func() { _ = backend.Close() }()

	result, err := backend.PurgeHistory()
	for _, backup := range result.Backups {
		fmt.Printf("backup written to %s\n", backup)
	}
	if err != nil {
		return fmt.Errorf("purging history: %w", err)
	}
	fmt.Printf("%d changes removed from history\n", result.Removed)
	if len(result.Backups) > 0 {
		fmt.Println("backups still contain the purged text; delete them if you're removing something sensitive")
	}
	return nil
}

// printHistory prints changes under a heading for each operation, since those are undone together.
func printHistory(w io.Writer, revs []store.Revision, full bool) {
	opID := ""
	for _, rev := range revs {
		if rev.OpID != opID {
			if opID != "" {
				fmt.Fprintf(w, "\n")
			}
			opID = rev.OpID
			fmt.Fprintf(w, "%s  %s  %s\n", rev.OpID, rev.Kind, rev.Created.Local().Format(time.DateTime))
		}

		change, entry := "changed", rev.After
		switch {
		case rev.Before == nil:
			change = "added"
		case rev.After == nil:
			change, entry = "deleted", rev.Before
		}
		if !full {
			fmt.Fprintf(w, "  %-7s  %s  %s\n", change, rev.EntryID, preview(entry.Content, 60))
			continue
		}

		fmt.Fprintf(w, "  %-7s  %s\n", change, rev.EntryID)
		printSnapshot(w, "before", rev.Before)
		printSnapshot(w, "after", rev.After)
	}
}

func printSnapshot(w io.Writer, label string, entry *store.Entry) {
	if entry == nil {
		return
	}
	fmt.Fprintf(w, "    %s: %s/%s [%s]\n", label, entry.Scope, entry.Category, strings.Join(entry.Tags, ", "))
	for line := range strings.Lines(entry.Content) {
		fmt.Fprintf(w, "      %s\n", strings.TrimRight(line, "\r\n"))
	}
}

// preview flattens text to a single line of at most n characters.
func preview(text string, n int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= n {
		return string(runes)
	}
	return string(runes[:n-1]) + "…"
}
