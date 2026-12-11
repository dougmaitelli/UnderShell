package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"sshrpg/src/domain"
)

// All economic writers serialize on the character's inventory row before
// changing any snapshot component. A no-op still returns the current state.
type economyChange func(bun.Tx) (changed bool, err error)

func changeEconomy(ctx context.Context, db bun.IDB, characterID int64, operation string, change economyChange) (*domain.Economy, error) {
	var snapshot *domain.Economy
	err := runEconomicTransaction(ctx, db, operation, func(tx bun.Tx) error {
		var err error
		snapshot, err = applyEconomyChange(ctx, tx, characterID, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func applyEconomyChange(ctx context.Context, tx bun.Tx, characterID int64, change economyChange) (*domain.Economy, error) {
	if err := lockInventory(ctx, tx, characterID); err != nil {
		return nil, err
	}
	changed, err := change(tx)
	if err != nil {
		return nil, err
	}
	if changed {
		if _, err := tx.ExecContext(ctx, "UPDATE inventories SET revision = revision + 1 WHERE character_id = ?", characterID); err != nil {
			return nil, fmt.Errorf("advance economy revision: %w", err)
		}
	}
	return readEconomy(ctx, tx, characterID)
}

func (r *BunInventoryRepository) LoadEconomy(ctx context.Context, characterID int64) (*domain.Economy, error) {
	// SQLite pins a snapshot at the first SELECT. PostgreSQL's default
	// READ COMMITTED takes a new snapshot at each SELECT, so opt out.
	opts := &sql.TxOptions{ReadOnly: true}
	if r.db.Dialect().Name() == dialect.PG {
		opts.Isolation = sql.LevelRepeatableRead
	}
	var snapshot *domain.Economy
	err := r.db.RunInTx(ctx, opts, func(ctx context.Context, tx bun.Tx) error {
		var err error
		snapshot, err = readEconomy(ctx, tx, characterID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

// Called with either a stable read snapshot or the character's writer lock.
func readEconomy(ctx context.Context, tx bun.Tx, characterID int64) (*domain.Economy, error) {
	snapshot := new(domain.Economy)
	err := tx.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT revision FROM inventories WHERE character_id = ?), 0),
		COALESCE((SELECT gold FROM character_progress WHERE character_id = ?), ?)`,
		characterID, characterID, domain.DefaultStartingGold).Scan(&snapshot.Revision, &snapshot.Gold)
	if err != nil {
		return nil, fmt.Errorf("read economy revision and gold: %w", err)
	}
	snapshot.Inventory, err = readInventory(ctx, tx, characterID)
	if err != nil {
		return nil, err
	}
	snapshot.Quests, err = NewQuestRepository(tx).FindByCharacter(ctx, characterID)
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}
