package main

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jimschubert/mnemonic/internal/config"
	"github.com/jimschubert/mnemonic/internal/daemon"
	"github.com/jimschubert/mnemonic/internal/store/sqlitestore"
)

type SQLiteBackupCmd struct {
	StorePath string `default:"${store_path}" required:"" help:"Path to the SQLite store file"`
	Out       string `help:"Where to write the backup (default: backups/ beside the store)"`
}

// Run writes a verified snapshot while the daemon keeps running.
func (s *SQLiteBackupCmd) Run(_ *slog.Logger, conf config.Config) error {
	conf.ApplyOverrides(config.Config{Store: config.Store{SQLitePathRaw: s.StorePath}})

	dest := s.Out
	if dest == "" {
		dest = sqlitestore.BackupPath(conf.SQLiteStorePath(), "manual", time.Now())
	}
	if err := sqlitestore.BackupFile(conf.SQLiteStorePath(), dest); err != nil {
		return fmt.Errorf("backing up sqlite store: %w", err)
	}
	fmt.Printf("backup written to %s\n", dest)
	return nil
}

type SQLiteRestoreCmd struct {
	StorePath string `default:"${store_path}" required:"" help:"Path to the SQLite store file"`
	File      string `arg:"" help:"Backup file to restore from"`
}

// Run replaces the store from a backup after confirming the daemon is stopped.
func (s *SQLiteRestoreCmd) Run(_ *slog.Logger, conf config.Config) error {
	conf.ApplyOverrides(config.Config{Store: config.Store{SQLitePathRaw: s.StorePath}})

	if daemon.IsRunning(conf) {
		return fmt.Errorf("daemon is running; stop it with 'mnemonic stop' before restoring")
	}
	preRestore, err := sqlitestore.Restore(s.File, conf.SQLiteStorePath(), time.Now())
	if err != nil {
		return fmt.Errorf("restoring sqlite store: %w", err)
	}
	if preRestore != "" {
		fmt.Printf("previous store saved to %s\n", preRestore)
	}
	fmt.Printf("restored store from %s\n", s.File)
	return nil
}
