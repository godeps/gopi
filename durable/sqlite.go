package durable

import (
	"context"
	"database/sql"
	_ "modernc.org/sqlite"
)

// OpenSQLite opens a pure-Go, single-process-friendly SQLite checkpoint store.
// The caller owns the database handle and must close it when finished.
func OpenSQLite(ctx context.Context, dsn string) (*Store, *sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		return nil, nil, err
	}
	if _, err = db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, nil, err
	}
	s, err := New(ctx, db, "sqlite")
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return s, db, nil
}
