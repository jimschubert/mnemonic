package main

import (
	"fmt"
	"log/slog"

	"github.com/jimschubert/mnemonic/internal/config"
)

type UndoCmd struct {
	journalFlags
	OpID  string `arg:"" name:"op_id" help:"ID of the operation to undo, from 'mnemonic store history'"`
	Force bool   `short:"f" help:"Undo even if entries changed since, losing those changes"`
}

func (c *UndoCmd) Run(_ *slog.Logger, conf config.Config) error {
	backend, err := c.open(conf)
	if err != nil {
		return err
	}
	defer func() { _ = backend.Close() }()

	op, err := backend.Undo(c.OpID, c.Force)
	if err != nil {
		return fmt.Errorf("undoing operation: %w", err)
	}
	for _, entry := range op.Puts {
		fmt.Printf("restored %s\n", entry.ID)
	}
	for _, id := range op.Deletes {
		fmt.Printf("removed %s\n", id)
	}
	fmt.Printf("to redo: mnemonic store undo %s\n", op.ID)
	return nil
}
