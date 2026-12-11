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

var progressBounds = []string{
	"level >= 1", "experience >= 0", "skill_points >= 0",
	"attack >= 0", "defense >= 0", "vitality >= 0", "gold >= 0",
}

const quantityBound = "quantity > 0"

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		switch db.Dialect().Name() {
		case dialect.SQLite:
			return migrateSQLiteEconomicChecks(ctx, db)
		case dialect.PG:
			return migratePostgresEconomicChecks(ctx, db)
		default:
			return fmt.Errorf("economic checks: unsupported dialect %s", db.Dialect().Name())
		}
	}, nil)
}

// Report a repairable row before adding constraints. Do not guess how much
// currency or inventory a player should have when a legacy value is invalid.
func validateEconomicRows(ctx context.Context, tx bun.Tx) error {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT character_id FROM character_progress WHERE NOT ("+
		strings.Join(progressBounds, " AND ")+") LIMIT 1").Scan(&id)
	switch {
	case err == nil:
		return fmt.Errorf("character_progress: character ID %d has level below 1 or negative experience, skill points, stats, or gold; repair the row and retry", id)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("validate character_progress: %w", err)
	}
	var slot int64
	err = tx.QueryRowContext(ctx, "SELECT character_id, slot FROM inventory_items WHERE NOT ("+quantityBound+") LIMIT 1").Scan(&id, &slot)
	switch {
	case err == nil:
		return fmt.Errorf("inventory_items: character ID %d slot %d has nonpositive quantity; repair the stack and retry", id, slot)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("validate inventory_items: %w", err)
	}
	return nil
}
