package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// The SQL files are compiled into the binary, so a deployment needs no extra files.
//
//go:embed migrations/*.sql
var embeddedMigrations embed.FS

const migrateUsage = "usage: migrate [up|status]"

// newMigrator reads the .sql files at the root of files. A PostgreSQL advisory
// lock stops two runs from applying migrations at the same time.
func newMigrator(db *sql.DB, files fs.FS) (*goose.Provider, error) {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectPostgres, db, files, goose.WithSessionLocker(locker))
}

// migrateUp applies every pending migration in version order. Each runs in its
// own transaction, and the first failure stops the run.
func migrateUp(ctx context.Context, db *sql.DB, files fs.FS, out io.Writer) error {
	m, err := newMigrator(db, files)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}

	results, err := m.Up(ctx)
	var partial *goose.PartialError
	if errors.As(err, &partial) {
		results = partial.Applied
	}
	for _, r := range results {
		fmt.Fprintf(out, "applied %s\n", r.Source.Path)
	}
	if partial != nil {
		return fmt.Errorf("migration %s failed: %w", partial.Failed.Source.Path, partial.Err)
	}
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if len(results) == 0 {
		fmt.Fprintln(out, "no pending migrations")
	}
	return nil
}

func migrateStatus(ctx context.Context, db *sql.DB, files fs.FS, out io.Writer) error {
	m, err := newMigrator(db, files)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	statuses, err := m.Status(ctx)
	if err != nil {
		return fmt.Errorf("migration status: %w", err)
	}
	for _, s := range statuses {
		fmt.Fprintf(out, "%-8s %s\n", s.State, s.Source.Path)
	}
	return nil
}

// runMigrateCommand handles "migrate [up|status]". It needs only the DB settings.
func runMigrateCommand(ctx context.Context, args []string, out io.Writer) error {
	run := migrateUp
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "up":
	case len(args) == 1 && args[0] == "status":
		run = migrateStatus
	default:
		return errors.New(migrateUsage)
	}

	files, err := fs.Sub(embeddedMigrations, "migrations")
	if err != nil {
		return err
	}
	if err := initDB(); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer closeDB()

	db := stdlib.OpenDBFromPool(dbPool)
	defer db.Close()
	return run(ctx, db, files, out)
}
