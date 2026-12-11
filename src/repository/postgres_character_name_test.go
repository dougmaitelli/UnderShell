package repository

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/migrate"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/migrations"
)

func TestPostgreSQLCharacterNameIdentity(t *testing.T) {
	dsn := os.Getenv("POSTGRES_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("POSTGRES_TEST_DATABASE_URL is not set")
	}
	// Run the real DDL against the connection's private temporary schema.
	// Nothing permanent is visible, including the game's migration history.
	driver := pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": "pg_temp"}))
	sqlDB := sql.OpenDB(driver)
	sqlDB.SetMaxOpenConns(1)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close PostgreSQL: %v", err)
		}
	})
	ctx := t.Context()
	legacy := migrate.NewMigrations()
	legacy.Add(migrations.Migrations.Sorted()[0])
	versions := migrate.NewMigrator(db, legacy, migrate.WithMarkAppliedOnSuccess(true))
	if err := versions.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := versions.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO characters (name, key_fingerprint, public_key_type, public_key,
		role, banned, created_at, last_seen_at) VALUES
		('Neςa', 'legacy-first', 'ssh-ed25519', 'key1', 'admin', TRUE, 'then', 'now'),
		('Neσa', 'legacy-second', 'ssh-ed25519', 'key2', 'user', FALSE, 'then', 'now')`)
	if err != nil {
		t.Fatal(err)
	}
	versions = migrate.NewMigrator(db, migrations.Migrations, migrate.WithMarkAppliedOnSuccess(true))
	if _, err := versions.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "Neςa") || !strings.Contains(err.Error(), "Neσa") {
		t.Fatalf("expected a diagnostic naming the conflicting legacy accounts, got %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE characters SET name = 'Neva' WHERE key_fingerprint = 'legacy-second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := versions.Migrate(ctx); err != nil {
		t.Fatalf("retry upgrade after resolving conflict: %v", err)
	}
	characters := NewCharacterRepository(db)
	for _, want := range []struct {
		lookup, display, fingerprint string
		role                         domain.CharacterRole
		banned                       bool
	}{
		{"NEΣA", "Neςa", "legacy-first", domain.CharacterRoleAdmin, true},
		{"NEVA", "Neva", "legacy-second", domain.CharacterRoleUser, false},
	} {
		account, err := characters.FindByFingerprint(ctx, want.fingerprint)
		if err != nil || account == nil || account.Name != want.display || account.Role != want.role || account.Banned != want.banned {
			t.Fatalf("upgraded account %q = (%+v, %v)", want.fingerprint, account, err)
		}
		found, err := characters.FindByName(ctx, want.lookup)
		if err != nil || found == nil || found.ID != account.ID {
			t.Fatalf("upgraded name %q = (%+v, %v)", want.lookup, found, err)
		}
	}
	testCharacterNameIdentity(t, characters)
}
