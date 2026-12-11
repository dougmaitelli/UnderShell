package persistence

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"github.com/uptrace/bun/migrate"

	"sshrpg/src/persistence/migrations"
)

func TestSQLiteLegacyEconomicMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	sqlDB, err := sql.Open(sqliteshim.ShimName, path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db := bun.NewDB(sqlDB, sqlitedialect.New())
	t.Cleanup(func() { _ = db.Close() })
	migrateBefore := func(version string) {
		t.Helper()
		legacy := migrate.NewMigrations()
		for _, m := range migrations.Migrations.Sorted() {
			if m.Name < version {
				legacy.Add(m)
			}
		}
		versions := migrate.NewMigrator(db, legacy, migrate.WithMarkAppliedOnSuccess(true))
		if err := versions.Init(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := versions.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	migrateBefore("202612100002")
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	scalar := func(stmt string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, stmt).Scan(&n); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
		return n
	}
	exec(`INSERT INTO character_progress VALUES (17, 4, 31, 2, 5, 6, 7, -1)`)
	exec(`INSERT INTO inventories (character_id, created_at) VALUES (17, 'before upgrade')`)
	exec(`INSERT INTO inventory_items VALUES (17, 3, 'steel_sword', 1)`)
	exec(`INSERT INTO character_equipment VALUES (17, 'weapon', 3)`)
	exec(`CREATE UNIQUE INDEX item_key_once ON inventory_items(character_id, item_key)`)
	exec(`CREATE TABLE quantity_changes (amount INTEGER)`)
	exec(`CREATE TRIGGER record_quantity AFTER UPDATE OF quantity ON inventory_items
		BEGIN INSERT INTO quantity_changes VALUES (NEW.quantity); END`)
	exec(`CREATE VIEW equipped_items AS SELECT e.character_id, e.equipment_slot, i.item_key, i.quantity
		FROM character_equipment e JOIN inventory_items i ON i.character_id=e.character_id AND i.slot=e.inventory_slot`)
	schemaVersion := scalar("PRAGMA schema_version")
	wantFailure := func(table string, details ...string) {
		t.Helper()
		migrated, err := OpenSQLite(path)
		if err == nil {
			_ = migrated.Close()
			t.Fatalf("upgraded with invalid %s data", table)
		}
		if !strings.Contains(err.Error(), table) || !strings.Contains(err.Error(), "17") {
			t.Fatalf("upgrade did not identify invalid %s row: %v", table, err)
		}
		for _, detail := range details {
			if !strings.Contains(err.Error(), detail) {
				t.Fatalf("missing %q in migration diagnostic: %v", detail, err)
			}
		}
		if got := scalar("PRAGMA schema_version"); got != schemaVersion {
			t.Fatalf("failed upgrade changed schema version from %d to %d", schemaVersion, got)
		}
	}
	wantFailure("character_progress")
	exec("UPDATE character_progress SET gold=83 WHERE character_id=17 AND gold=-1")
	exec("INSERT INTO inventory_items VALUES (17, 4, 'potion', 0)")
	wantFailure("inventory_items")
	exec("UPDATE inventory_items SET quantity=2 WHERE character_id=17 AND slot=4 AND quantity=0")

	// Reproduce a database already marked current by the range-only release.
	migrateBefore("202612100005")
	schemaVersion = scalar("PRAGMA schema_version")
	exec("UPDATE character_progress SET gold=83.5 WHERE character_id=17")
	exec("UPDATE inventory_items SET quantity='unknown' WHERE character_id=17 AND slot=4")
	exec("UPDATE inventories SET revision=0.5 WHERE character_id=17")
	wantFailure("character_progress", "gold")
	exec("UPDATE character_progress SET gold=83 WHERE character_id=17 AND gold=83.5")
	wantFailure("inventory_items", "quantity", "slot 4")
	exec("UPDATE inventory_items SET quantity=2 WHERE character_id=17 AND slot=4 AND quantity='unknown'")
	wantFailure("inventories", "revision")
	exec("UPDATE inventories SET revision=0 WHERE character_id=17 AND revision=0.5")

	upgraded, err := OpenSQLite(path)
	if err != nil {
		t.Fatalf("retry after repairing rows: %v", err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	if scalar(`SELECT COUNT(*) FROM inventories WHERE character_id=17 AND created_at='before upgrade' AND revision=0`) != 1 {
		t.Fatal("legacy inventory did not retain its contents and receive a starting revision")
	}
	if scalar(`SELECT COUNT(*) FROM character_progress WHERE character_id=17 AND level=4
		AND experience=31 AND skill_points=2 AND attack=5 AND defense=6 AND vitality=7 AND gold=83`) != 1 ||
		scalar(`SELECT COUNT(*) FROM equipped_items WHERE character_id=17 AND equipment_slot='weapon'
			AND item_key='steel_sword' AND quantity=1`) != 1 ||
		scalar(`SELECT COUNT(*) FROM inventory_items WHERE character_id=17 AND slot=4 AND item_key='potion' AND quantity=2`) != 1 {
		t.Fatal("upgrade did not preserve progress, inventory and equipment")
	}
	for _, stmt := range []string{
		"INSERT INTO character_progress(character_id, level, experience, skill_points) VALUES (18, 0, 0, 0)",
		"UPDATE character_progress SET level=0 WHERE character_id=17",
		"UPDATE character_progress SET experience=-1 WHERE character_id=17",
		"UPDATE character_progress SET skill_points=-1 WHERE character_id=17",
		"UPDATE character_progress SET attack=-1 WHERE character_id=17",
		"UPDATE character_progress SET defense=-1 WHERE character_id=17",
		"UPDATE character_progress SET vitality=-1 WHERE character_id=17",
		"UPDATE character_progress SET gold=-1 WHERE character_id=17",
		"INSERT INTO inventory_items VALUES (18, 1, 'other', -1)",
		"UPDATE inventory_items SET quantity=0 WHERE character_id=17 AND slot=3",
		"UPDATE character_progress SET gold=0.5 WHERE character_id=17",
		"INSERT INTO inventory_items VALUES (18, 1, 'other', 'unknown')",
		"UPDATE inventories SET revision=1.5 WHERE character_id=17",
		"INSERT INTO inventory_items VALUES (17, 5, 'steel_sword', 1)", // custom unique index
	} {
		if _, err := upgraded.sql.ExecContext(ctx, stmt); err == nil {
			t.Errorf("upgrade accepted %s", stmt)
		}
	}
	exec("INSERT INTO character_progress(character_id, level, experience, skill_points) VALUES (18, 1, 0, 0)")
	if scalar("SELECT COUNT(*) FROM character_progress WHERE character_id=18 AND attack=0 AND defense=0 AND vitality=0 AND gold=100") != 1 {
		t.Fatal("upgrade lost progress defaults")
	}
	exec("UPDATE inventory_items SET quantity=3 WHERE character_id=17 AND slot=3")
	if scalar("SELECT COUNT(*) FROM quantity_changes WHERE amount=3") != 1 {
		t.Fatal("upgrade lost inventory trigger")
	}
	// Use the migration connection pool to catch foreign_keys left disabled.
	if _, err := upgraded.sql.ExecContext(ctx, "DELETE FROM inventory_items WHERE character_id=17 AND slot=3"); err != nil {
		t.Fatal(err)
	}
	if scalar("SELECT COUNT(*) FROM character_equipment WHERE character_id=17") != 0 {
		t.Fatal("deleting upgraded inventory item did not cascade to equipment")
	}

	// Simulate a restart after DDL committed but before Bun recorded it.
	exec("UPDATE inventories SET revision=7 WHERE character_id=17")
	exec("DELETE FROM bun_migrations WHERE name IN ('202612100002','202612100004','202612100005')")
	schemaVersion = scalar("PRAGMA schema_version")
	if err := upgraded.applyMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if got := scalar("PRAGMA schema_version"); got != schemaVersion {
		t.Fatalf("rerun rebuilt constrained schema: version %d -> %d", schemaVersion, got)
	}
	if got := scalar("SELECT revision FROM inventories WHERE character_id=17"); got != 7 {
		t.Fatalf("rerun reset economy revision to %d", got)
	}
}
