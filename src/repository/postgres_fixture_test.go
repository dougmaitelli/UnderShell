package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"
)

// postgresTestDSN never returns the maintenance URL to application code: even
// opening it with persistence.Open would run migrations against existing data.
func postgresTestDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("POSTGRES_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("POSTGRES_TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("POSTGRES_TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	maintenance := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	closeDatabase(t, maintenance)

	// Only generated identifiers reach CREATE/DROP. Never adopt an
	// existing database on collision or register its deletion if CREATE fails.
	name := "undershell_test_" + strings.ToLower(rand.Text())
	if _, err := maintenance.ExecContext(t.Context(), "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		t.Fatalf("create isolated PostgreSQL test database (test role requires CREATEDB): %v", err)
	}
	t.Cleanup(func() {
		// Test pools registered by callers close first. t.Context is already canceled.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := maintenance.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Errorf("drop PostgreSQL test database %s: %v", name, err)
		}
	})

	u.Path, u.RawPath = "/"+name, ""
	q := u.Query()
	q.Set("search_path", "public")
	u.RawQuery = q.Encode()
	scoped := u.String()
	// Reject endpoints that redirect database names before running any migrations.
	probe := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(scoped)))
	defer func() {
		if err := probe.Close(); err != nil {
			t.Errorf("close PostgreSQL verification connection: %v", err)
		}
	}()
	var actual string
	if err := probe.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&actual); err != nil {
		t.Fatalf("connect to isolated PostgreSQL test database: %v", err)
	}
	if actual != name {
		t.Fatalf("PostgreSQL connected to %q instead of the test database %q", actual, name)
	}
	return scoped
}
