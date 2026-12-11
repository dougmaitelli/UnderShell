package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		if db.Dialect().Name() != dialect.SQLite {
			return nil // PostgreSQL already enforces integer column types.
		}
		return rebuildSQLiteTables(ctx, db, addEconomicIntegerChecks)
	}, nil)
}

func addEconomicIntegerChecks(ctx context.Context, tx bun.Tx) error {
	tables := []struct {
		name, rowKey string
		columns      []string
		checks       []string
	}{
		{name: "character_progress", rowKey: "printf('character ID %s', character_id)", columns: []string{"level", "experience", "skill_points", "attack", "defense", "vitality", "gold"}},
		{name: "inventory_items", rowKey: "printf('character ID %s slot %s', character_id, slot)", columns: []string{"quantity"}},
		{name: "inventories", rowKey: "printf('character ID %s', character_id)", columns: []string{"revision"}},
	}
	// Scan each table once and report the first bad field before any rebuild.
	// Test the stored type, not CAST(value AS INTEGER), which would lose data.
	for i := range tables {
		t := &tables[i]
		var field strings.Builder
		field.WriteString("CASE")
		for _, column := range t.columns {
			check := "typeof(" + column + ") = 'integer'"
			t.checks = append(t.checks, check)
			fmt.Fprintf(&field, " WHEN NOT (%s) THEN '%s'", check, column)
		}
		field.WriteString(" END")
		query := "SELECT " + t.rowKey + ", " + field.String() + " AS invalid_column FROM " + t.name + " WHERE invalid_column IS NOT NULL LIMIT 1"
		var key, column string
		err := tx.QueryRowContext(ctx, query).Scan(&key, &column)
		if err == nil {
			return fmt.Errorf("%s: %s has non-integer %s; repair the row and retry", t.name, key, column)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("validate integer storage in %s: %w", t.name, err)
		}
	}
	for _, t := range tables {
		if err := addSQLiteChecks(ctx, tx, t.name, t.checks); err != nil {
			return fmt.Errorf("add integer checks to %s: %w", t.name, err)
		}
	}
	return nil
}
