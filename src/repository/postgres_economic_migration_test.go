package repository

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/migrate"

	"sshrpg/src/persistence/migrations"
)

func TestPostgreSQLEconomicMigration(t *testing.T) {
	ctx := t.Context()
	db := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(postgresTestDSN(t)))), pgdialect.New())
	closeDatabase(t, db)
	legacy := migrate.NewMigrations()
	for _, migration := range migrations.Migrations.Sorted() {
		if migration.Name < "202612100002" {
			legacy.Add(migration)
		}
	}
	versions := migrate.NewMigrator(db, legacy, migrate.WithMarkAppliedOnSuccess(true))
	if err := versions.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := versions.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d, want %d (err %v)", query, got, want, err)
		}
	}
	exec(`INSERT INTO character_progress (character_id, level, experience, skill_points, attack, defense, vitality, gold)
		VALUES (42, 4, 17, 3, 5, 7, 2, -9)`)
	exec(`INSERT INTO inventories (character_id, created_at) VALUES (42, 'before upgrade')`)
	exec(`INSERT INTO inventory_items (character_id, slot, item_key, quantity) VALUES (42, 8, 'boots', 0)`)
	exec(`INSERT INTO character_equipment (character_id, equipment_slot, inventory_slot) VALUES (42, 'feet', 8)`)
	const checks = `SELECT count(*) FROM pg_catalog.pg_constraint WHERE contype = 'c'
		AND conrelid IN ('character_progress'::regclass, 'inventory_items'::regclass)`
	versions = migrate.NewMigrator(db, migrations.Migrations, migrate.WithMarkAppliedOnSuccess(true))
	failedUpgrade := func(table string) {
		t.Helper()
		if _, err := versions.Migrate(ctx); err == nil || !strings.Contains(err.Error(), table) || !strings.Contains(err.Error(), "42") {
			t.Fatalf("expected bad legacy row diagnostic for %s, got %v", table, err)
		}
		count(checks, 0)
		count(`SELECT count(*) FROM bun_migrations WHERE name = '202612100002'`, 0)
	}
	failedUpgrade("character_progress")
	count(`SELECT count(*) FROM character_progress WHERE character_id = 42 AND gold = -9`, 1)
	exec(`UPDATE character_progress SET gold = 15 WHERE character_id = 42`)
	failedUpgrade("inventory_items")
	count(`SELECT count(*) FROM inventory_items WHERE character_id = 42 AND slot = 8 AND quantity = 0`, 1)
	exec(`UPDATE inventory_items SET quantity = 3 WHERE character_id = 42 AND slot = 8`)

	upgrade := func() {
		t.Helper()
		if _, err := versions.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		count(checks, 8)
		count(checks+" AND convalidated", 8)
	}
	upgrade()
	count(`SELECT count(*) FROM inventories WHERE character_id=42 AND created_at='before upgrade' AND revision=0`, 1)
	// The first attempt committed its DDL but crashed before recording its
	// version. Its standard checks must be reused, just like inline checks
	// already installed by the historical checked entity definitions.
	exec(`UPDATE inventories SET revision=7 WHERE character_id=42`)
	exec(`DELETE FROM bun_migrations WHERE name IN ('202612100002','202612100004')`)
	upgrade()
	count(`SELECT count(*) FROM inventories WHERE character_id=42 AND revision=7`, 1)
	count(`SELECT count(*) FROM character_progress p JOIN inventory_items i USING (character_id)
		JOIN character_equipment e ON e.character_id = i.character_id AND e.inventory_slot = i.slot
		WHERE p.character_id = 42 AND p.level = 4 AND p.experience = 17 AND p.skill_points = 3
		AND p.attack = 5 AND p.defense = 7 AND p.vitality = 2 AND p.gold = 15
		AND i.slot = 8 AND i.item_key = 'boots' AND i.quantity = 3 AND e.equipment_slot = 'feet'`, 1)

	exec(`UPDATE character_progress SET level = 1, experience = 0, skill_points = 0, attack = 0, defense = 0, vitality = 0, gold = 0`)
	exec(`UPDATE inventory_items SET quantity = 1`)
	reject := func(query string) {
		t.Helper()
		_, err := db.ExecContext(ctx, query)
		var pgErr pgdriver.Error
		if !errors.As(err, &pgErr) || pgErr.Field('C') != "23514" {
			t.Fatalf("%s: expected CHECK violation, got %v", query, err)
		}
	}
	for _, assignment := range []string{"level = 0", "experience = -1", "skill_points = -1", "attack = -1", "defense = -1", "vitality = -1", "gold = -1"} {
		reject("UPDATE character_progress SET " + assignment)
	}
	reject(`UPDATE inventory_items SET quantity = 0`)
	reject(`INSERT INTO inventory_items (character_id, slot, item_key, quantity) VALUES (42, 9, 'boots', -1)`)
	reject(`INSERT INTO character_progress (character_id, level, experience, skill_points) VALUES (43, 0, 0, 0)`)
	exec(`INSERT INTO character_progress (character_id, level, experience, skill_points) VALUES (43, 1, 0, 0)`)
	count(`SELECT count(*) FROM character_progress WHERE character_id = 43 AND attack = 0 AND defense = 0 AND vitality = 0 AND gold = 100`, 1)
	exec(`DELETE FROM inventory_items WHERE character_id = 42 AND slot = 8`)
	count(`SELECT count(*) FROM character_equipment WHERE character_id = 42`, 0)
}
