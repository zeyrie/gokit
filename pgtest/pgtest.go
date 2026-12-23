// Package pgtest gives every test its own fresh, fully migrated PostgreSQL database.
//
// Migrating a database for each test is slow, so pgtest migrates once into a template database and
// clones it per test with CREATE DATABASE … TEMPLATE, which takes milliseconds. Tests can then run in
// parallel without seeing each other's data.
//
// The template's name includes a version string supplied by the caller (for example a hash of the
// migration files). When the schema changes, a new template is built and older templates with the same
// prefix are dropped. Concurrent test processes coordinate through a PostgreSQL advisory lock.
//
//	url := pgtest.New(t, pgtest.Options{
//		AdminURL: os.Getenv("TEST_DATABASE_URL"),
//		Prefix:   "myapp",
//		Version:  schemaHash,
//		Migrate:  func(ctx context.Context, url string) error { return migrate(ctx, url) },
//	})
package pgtest

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
)

// Options configures where and how test databases are made.
type Options struct {
	// AdminURL connects as a role that may create and drop databases.
	AdminURL string
	// Prefix starts every database name pgtest creates, e.g. "myapp". Lowercase letters, digits and
	// underscores only.
	Prefix string
	// Version changes whenever the schema changes (e.g. a hash of the migrations).
	Version string
	// Migrate brings the database at databaseURL to the current schema. It must close its connections
	// before returning, because a template can't be cloned while anyone is connected to it.
	Migrate func(ctx context.Context, databaseURL string) error
}

const timeout = 2 * time.Minute

// New creates a fresh database for t, cloned from the migrated template, and drops it when the test ends.
// It returns the new database's connection URL.
func New(t testing.TB, opts Options) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := opts.validate(); err != nil {
		t.Fatalf("pgtest: %v", err)
	}
	name := opts.Prefix + "_test_" + strings.ReplaceAll(uuid.NewV4().String(), "-", "")
	if err := create(ctx, opts, name); err != nil {
		t.Fatalf("pgtest: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := exec(ctx, opts.AdminURL, "DROP DATABASE IF EXISTS "+ident(name)+" WITH (FORCE)"); err != nil {
			t.Logf("pgtest: drop database %s: %v", name, err)
		}
	})

	dbURL, err := withDatabase(opts.AdminURL, name)
	if err != nil {
		t.Fatalf("pgtest: %v", err)
	}
	return dbURL
}

func (o Options) validate() error {
	switch {
	case o.AdminURL == "":
		return errors.New("option AdminURL is required")
	case o.Prefix == "" || strings.Trim(o.Prefix, "abcdefghijklmnopqrstuvwxyz0123456789_") != "":
		return fmt.Errorf("option Prefix %q must be lowercase letters, digits and underscores", o.Prefix)
	case o.Migrate == nil:
		return errors.New("option Migrate is required")
	}
	return nil
}

// templateName is short enough for PostgreSQL's 63-byte identifier limit whatever the version string.
func (o Options) templateName() string {
	return fmt.Sprintf("%s_tpl_%016x", o.Prefix, fnvHash(o.Version))
}

// create clones the template into a new database, building the template first if it doesn't exist yet.
//
// Both steps happen under one lock, shared by every test process using the prefix. Otherwise a process with
// another schema version could drop the template as stale just before it is cloned.
func create(ctx context.Context, opts Options, name string) error {
	admin, err := pgx.Connect(ctx, opts.AdminURL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = admin.Close(context.WithoutCancel(ctx)) }() // also releases the lock

	lockID := int64(fnvHash(opts.Prefix + "_tpl")) //nolint:gosec // any 64-bit value is a valid lock key
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", lockID); err != nil {
		return fmt.Errorf("lock: %w", err)
	}

	template := opts.templateName()
	if err := ensureTemplate(ctx, admin, opts, template); err != nil {
		return fmt.Errorf("template %s: %w", template, err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident(name)+" TEMPLATE "+ident(template)); err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	return nil
}

// ensureTemplate builds the template if it doesn't exist yet. The caller holds the lock.
func ensureTemplate(ctx context.Context, admin *pgx.Conn, opts Options, template string) error {
	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", template).Scan(&exists); err != nil {
		return fmt.Errorf("look up: %w", err)
	}
	if exists {
		return nil
	}
	return buildTemplate(ctx, admin, opts, template)
}

func buildTemplate(ctx context.Context, admin *pgx.Conn, opts Options, template string) error {
	if err := dropStaleTemplates(ctx, admin, opts.Prefix); err != nil {
		return err
	}
	// Build under a temporary name and rename at the end, so a failed migration never leaves a broken
	// template behind under the real name.
	building := template + "_wip"
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(building)+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("clear: %w", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident(building)); err != nil {
		return fmt.Errorf("create: %w", err)
	}
	dbURL, err := withDatabase(opts.AdminURL, building)
	if err != nil {
		return err
	}
	if err := opts.Migrate(ctx, dbURL); err != nil {
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE IF EXISTS "+ident(building)+" WITH (FORCE)")
		return fmt.Errorf("migrate: %w", err)
	}
	for _, stmt := range []string{
		"ALTER DATABASE " + ident(building) + " RENAME TO " + ident(template),
		"ALTER DATABASE " + ident(template) + " WITH IS_TEMPLATE true ALLOW_CONNECTIONS false",
	} {
		if _, err := admin.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("finish: %w", err)
		}
	}
	return nil
}

// dropStaleTemplates removes templates built for older schema versions.
func dropStaleTemplates(ctx context.Context, admin *pgx.Conn, prefix string) error {
	rows, err := admin.Query(ctx, "SELECT datname FROM pg_database WHERE datistemplate AND starts_with(datname, $1)", prefix+"_tpl_")
	if err != nil {
		return fmt.Errorf("list templates: %w", err)
	}
	stale, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list templates: %w", err)
	}
	for _, name := range stale {
		for _, stmt := range []string{
			"ALTER DATABASE " + ident(name) + " WITH IS_TEMPLATE false",
			"DROP DATABASE IF EXISTS " + ident(name) + " WITH (FORCE)",
		} {
			if _, err := admin.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("drop stale template %s: %w", name, err)
			}
		}
	}
	return nil
}

func exec(ctx context.Context, adminURL, stmt string) error {
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	_, err = conn.Exec(ctx, stmt)
	return err
}

func withDatabase(rawURL, name string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse admin URL: %w", err)
	}
	u.Path = "/" + name
	return u.String(), nil
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func fnvHash(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}
