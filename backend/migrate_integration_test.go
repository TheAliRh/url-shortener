//go:build integration

package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// freshDB creates an empty database, so migrations start from zero.
func freshDB(t *testing.T) *sql.DB {
	t.Helper()
	setupIntegration(t)

	name := fmt.Sprintf("migrate_test_%d_%d", time.Now().UnixNano(), rand.IntN(1000))
	if _, err := dbPool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database (the test user needs CREATEDB): %v", err)
	}
	config := dbPool.Config().ConnConfig.Copy()
	config.Database = name
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() {
		_ = db.Close()
		if _, err := dbPool.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database: %v", err)
		}
	})
	return db
}

func realMigrations(t *testing.T) fs.FS {
	t.Helper()
	files, err := fs.Sub(embeddedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func up(t *testing.T, db *sql.DB, files fs.FS) string {
	t.Helper()
	var out strings.Builder
	if err := migrateUp(context.Background(), db, files, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func scalar[T any](t *testing.T, db *sql.DB, query string) T {
	t.Helper()
	var v T
	if err := db.QueryRow(query).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v
}

const appliedCount = `SELECT count(*) FROM goose_db_version WHERE version_id > 0 AND is_applied`

func TestIntegrationMigrateFreshDatabase(t *testing.T) {
	db := freshDB(t)
	files := realMigrations(t)

	out := up(t, db, files)
	first, second, third := strings.Index(out, "001_"), strings.Index(out, "002_"), strings.Index(out, "003_")
	if first < 0 || second < first || third < second {
		t.Errorf("not applied in order:\n%s", out)
	}
	for _, table := range []string{"urls", "users", "api_keys", "sessions"} {
		if !scalar[bool](t, db, "SELECT to_regclass('"+table+"') IS NOT NULL") {
			t.Errorf("table %s is missing", table)
		}
	}
	applied := scalar[int](t, db, appliedCount)
	if out := up(t, db, files); out != "no pending migrations\n" {
		t.Errorf("second run: %q", out)
	}
	if got := scalar[int](t, db, appliedCount); got != applied {
		t.Errorf("version records went from %d to %d", applied, got)
	}
}

func TestIntegrationMigrateSequentialUpgradeKeepsData(t *testing.T) {
	db := freshDB(t)
	files := realMigrations(t)
	first, err := fs.ReadFile(files, "001_create_urls.sql")
	if err != nil {
		t.Fatal(err)
	}

	up(t, db, fstest.MapFS{"001_create_urls.sql": {Data: first}})
	if _, err := db.Exec(`INSERT INTO urls (short_url, long_url, created_at, updated_at)
		VALUES ('old', 'https://example.com/old', now(), now())`); err != nil {
		t.Fatal(err)
	}
	if out := up(t, db, files); strings.Contains(out, "001_") {
		t.Errorf("001 was applied twice:\n%s", out)
	}

	owner := scalar[string](t, db, `SELECT u.email FROM urls JOIN users u ON u.id = urls.user_id WHERE short_url = 'old'`)
	if owner != "legacy@local" {
		t.Errorf("owner = %q, want legacy@local", owner)
	}
}

// A database set up by hand with psql has the tables but no version records.
func TestIntegrationMigrateAdoptsUntrackedSchema(t *testing.T) {
	db := freshDB(t)
	files := realMigrations(t)
	names, err := fs.Glob(files, "*.sql") // sorted
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		query, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(query)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO users (email, password_hash) VALUES ('a@example.test', 'hash');
		INSERT INTO urls (short_url, long_url, created_at, updated_at, user_id)
			SELECT 'keep', 'https://example.com', now(), now(), id FROM users WHERE email = 'a@example.test';
		INSERT INTO sessions (user_id, token_hash, expires_at)
			SELECT id, '\x01', now() + interval '1 day' FROM users WHERE email = 'a@example.test'`); err != nil {
		t.Fatal(err)
	}

	up(t, db, files)

	kept := scalar[int](t, db, `SELECT count(*) FROM urls
		JOIN users u ON u.id = urls.user_id JOIN sessions s ON s.user_id = u.id
		WHERE short_url = 'keep' AND u.email = 'a@example.test' AND u.password_hash = 'hash'`)
	if kept != 1 {
		t.Error("existing data was lost or changed")
	}
}

func TestIntegrationMigrateFailure(t *testing.T) {
	db := freshDB(t)
	files := fstest.MapFS{
		"001_good.sql":  {Data: []byte("-- +goose Up\nCREATE TABLE one (id int);\n")},
		"002_bad.sql":   {Data: []byte("-- +goose Up\nCREATE TABLE half (id int);\nSELECT * FROM missing_table;\n")},
		"003_after.sql": {Data: []byte("-- +goose Up\nCREATE TABLE three (id int);\n")},
	}

	var out strings.Builder
	err := migrateUp(context.Background(), db, files, &out)
	if err == nil || !strings.Contains(err.Error(), "002_bad.sql") || !strings.Contains(err.Error(), "missing_table") {
		t.Fatalf("error should name the file and cause, got %v", err)
	}
	if !strings.Contains(out.String(), "001_good.sql") {
		t.Errorf("earlier success not reported: %q", out.String())
	}
	for _, table := range []string{"half", "three"} {
		if scalar[bool](t, db, "SELECT to_regclass('"+table+"') IS NOT NULL") {
			t.Errorf("table %s should not exist", table)
		}
	}
	if got := scalar[int](t, db, appliedCount); got != 1 {
		t.Errorf("%d migrations recorded, want 1", got)
	}

	// Fixing the file and running again finishes the job.
	files["002_bad.sql"] = &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE half (id int);\n")}
	up(t, db, files)
	if got := scalar[int](t, db, appliedCount); got != 3 {
		t.Errorf("%d migrations recorded, want 3", got)
	}
}

func TestIntegrationMigrateConcurrentRuns(t *testing.T) {
	db := freshDB(t)
	files := realMigrations(t)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = migrateUp(context.Background(), db, files, io.Discard) })
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	names, _ := fs.Glob(files, "*.sql")
	if got := scalar[int](t, db, appliedCount); got != len(names) {
		t.Errorf("%d records for %d migrations", got, len(names))
	}
}
