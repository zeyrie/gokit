package pgtest_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeyrie/crowzex/pkg/pgtest"
)

// PGTEST_DATABASE_URL points at a Postgres role that may create databases; the tests skip without it.
func options(t *testing.T, version string) pgtest.Options {
	t.Helper()
	admin := os.Getenv("PGTEST_DATABASE_URL")
	if admin == "" {
		t.Skip("PGTEST_DATABASE_URL not set")
	}
	return pgtest.Options{
		AdminURL: admin,
		Prefix:   "pgtest_selftest",
		Version:  version,
		Migrate: func(ctx context.Context, url string) error {
			conn, err := pgx.Connect(ctx, url)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close(ctx) }()
			_, err = conn.Exec(ctx, "CREATE TABLE notes (body text NOT NULL)")
			return err
		},
	}
}

func TestDatabasesAreMigratedAndIsolated(t *testing.T) {
	opts := options(t, "v1")
	ctx := context.Background()
	first, second := connect(t, pgtest.New(t, opts)), connect(t, pgtest.New(t, opts))

	if _, err := first.Exec(ctx, "INSERT INTO notes VALUES ('only in the first')"); err != nil {
		t.Fatal(err)
	}
	if n := count(t, second); n != 0 {
		t.Errorf("second database sees %d rows from the first", n)
	}
	if n := count(t, first); n != 1 {
		t.Errorf("first database has %d rows, want 1", n)
	}
}

func TestNewVersionReplacesTheTemplate(t *testing.T) {
	ctx := context.Background()
	pgtest.New(t, options(t, "old"))
	pgtest.New(t, options(t, "new"))

	admin := connect(t, os.Getenv("PGTEST_DATABASE_URL"))
	var templates int
	err := admin.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datistemplate AND starts_with(datname, 'pgtest_selftest_tpl_')").Scan(&templates)
	if err != nil {
		t.Fatal(err)
	}
	if templates != 1 {
		t.Errorf("%d templates left, want only the newest", templates)
	}
}

// Two checkouts with different migrations can share a server: neither may drop the template the other is about
// to clone.
func TestVersionsCanBeUsedAtTheSameTime(t *testing.T) {
	for _, version := range []string{"left", "right"} {
		opts := options(t, version)
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			for range 5 {
				pgtest.New(t, opts)
			}
		})
	}
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func count(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), "SELECT count(*) FROM notes").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
