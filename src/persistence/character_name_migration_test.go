package persistence

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"github.com/uptrace/bun/migrate"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/migrations"
)

func TestCharacterNameMigrationCollisionAndRetry(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	sqlDB, err := sql.Open(sqliteshim.ShimName, path)
	if err != nil {
		t.Fatal(err)
	}
	db := bun.NewDB(sqlDB, sqlitedialect.New())
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close legacy database: %v", err)
		}
	})
	legacy := migrate.NewMigrations()
	legacy.Add(migrations.Migrations.Sorted()[0])
	versions := migrate.NewMigrator(db, legacy, migrate.WithMarkAppliedOnSuccess(true))
	if err := versions.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := versions.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO characters (id, name, key_fingerprint, public_key_type, public_key,
		role, banned, created_at, last_seen_at) VALUES (?, ?, ?, 'ssh-ed25519', 'key', ?, ?, 'then', 'now')`
	if _, err := db.ExecContext(ctx, insert, 10, "Σage", "first", "admin", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, insert, 11, "ςage", "second", "user", true); err != nil {
		t.Fatal(err)
	}
	if migrated, err := OpenSQLite(path); err == nil {
		_ = migrated.Close()
		t.Fatal("upgrade accepted two accounts with the same name identity")
	} else if !strings.Contains(err.Error(), "Σage") || !strings.Contains(err.Error(), "ςage") {
		t.Fatalf("upgrade did not identify both conflicting names: %v", err)
	}
	type account struct {
		ID             int64
		Name           string
		KeyFingerprint string
		Role           string
		Banned         bool
	}
	accounts := []account{{10, "Σage", "first", "admin", false}, {11, "ςage", "second", "user", true}}
	checkAccounts := func() {
		t.Helper()
		var got []account
		err := db.NewSelect().Table("characters").Column("id", "name", "key_fingerprint", "role", "banned").
			Order("id").Scan(ctx, &got)
		if err != nil || !reflect.DeepEqual(got, accounts) {
			t.Fatalf("accounts = (%+v, %v), want %+v", got, err, accounts)
		}
	}
	checkAccounts()
	var partialColumns int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('characters') WHERE name = 'name_key'").Scan(&partialColumns); err != nil || partialColumns != 0 {
		t.Fatalf("failed upgrade left a partial schema: columns=%d, err=%v", partialColumns, err)
	}
	// The failed migration leaves the old uniqueness constraint in force.
	if _, err := db.ExecContext(ctx, insert, 12, "ΣAGE", "third", "user", false); err == nil {
		t.Fatal("old name uniqueness was lost on rollback")
	}
	accounts[1].Name = "  Seer  "
	if _, err := db.ExecContext(ctx, "UPDATE characters SET name = ? WHERE id = ?", accounts[1].Name, accounts[1].ID); err != nil {
		t.Fatal(err)
	}
	migrated, err := OpenSQLite(path)
	if err != nil {
		t.Fatalf("retry migration after resolving collision: %v", err)
	}
	t.Cleanup(func() {
		if err := migrated.Close(); err != nil {
			t.Errorf("close upgraded database: %v", err)
		}
	})
	checkAccounts()
	for _, want := range accounts {
		var id int64
		if err := db.QueryRowContext(ctx, "SELECT id FROM characters WHERE name_key = ?", domain.CharacterNameKey(want.Name)).Scan(&id); err != nil || id != want.ID {
			t.Fatalf("backfilled name %q: ID %d, err=%v", want.Name, id, err)
		}
	}
	if _, err := db.ExecContext(ctx, insert, 12, "Third", "third", "user", false); err == nil {
		t.Fatal("upgraded database accepted a registration without a name key")
	}
}
