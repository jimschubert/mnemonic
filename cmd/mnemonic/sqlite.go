package main

type SQLiteCmd struct {
	Import  SQLiteImportCmd  `cmd:"import" help:"Import entries from a YAML store to a SQLite store"`
	Export  SQLiteExportCmd  `cmd:"export" help:"Export entries from a SQLite store to a YAML store"`
	Backup  SQLiteBackupCmd  `cmd:"backup" help:"Write a verified copy of the SQLite store"`
	Restore SQLiteRestoreCmd `cmd:"restore" help:"Replace the SQLite store with a backup (daemon must be stopped)"`
}
