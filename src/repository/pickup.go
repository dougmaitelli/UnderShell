package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"

	"sshrpg/src/domain"
)

// Both operations contend on the same immutable key. In particular, a read
// that sees no row cannot distinguish a rolled back store from a pending one.
const insertPickupReceipt = `INSERT INTO pickup_receipts (receipt, credited) VALUES (?, ?) ON CONFLICT (receipt) DO NOTHING`

func readPickupReceipt(ctx context.Context, db bun.IDB, receipt string) (bool, error) {
	var credited bool
	err := db.QueryRowContext(ctx, `SELECT credited FROM pickup_receipts WHERE receipt = ?`, receipt).Scan(&credited)
	return credited, err
}

func (r *BunInventoryRepository) ResolvePickup(ctx context.Context, receipt string) (bool, error) {
	// Autocommit the tombstone before reporting rollback. An unsuccessful
	// acknowledgment is safe to retry because neither outcome can change.
	result, err := r.db.ExecContext(ctx, insertPickupReceipt, receipt, false)
	if err != nil {
		return false, fmt.Errorf("fence pickup receipt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n == 1 {
		return false, err
	}
	return readPickupReceipt(ctx, r.db, receipt)
}

func (r *BunInventoryRepository) StorePickup(ctx context.Context, characterID int64, receipt, itemKey string, maxStack int) (*domain.Economy, error) {
	if maxStack < 1 {
		return nil, errors.New("max stack must be at least 1")
	}
	var snapshot *domain.Economy
	err := runEconomicTransaction(ctx, r.db, "store pickup", func(tx bun.Tx) error {
		result, err := tx.ExecContext(ctx, insertPickupReceipt, receipt, true)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			credited, err := readPickupReceipt(ctx, tx, receipt)
			if err != nil {
				return err
			}
			if !credited {
				return errors.New("pickup receipt already canceled")
			}
		}
		snapshot, err = applyEconomyChange(ctx, tx, characterID, func(tx bun.Tx) (bool, error) {
			if n == 0 {
				return false, nil
			}
			return true, addItems(ctx, tx, characterID, itemKey, maxStack, 1)
		})
		return err
	})
	if err != nil {
		var commitErr *transactionCommitError
		if errors.As(err, &commitErr) && !knownCommitRollback(commitErr.err) {
			return snapshot, fmt.Errorf("%w: %w", domain.ErrPickupUncertain, err)
		}
		return nil, err
	}
	return snapshot, nil
}

func knownCommitRollback(err error) bool {
	// The transaction has a single owner: if database/sql already finished
	// it before our sole Commit call, it was automatically rolled back.
	// A driver timeout or cancellation during Commit is not such proof.
	if err == sql.ErrTxDone {
		return true
	}
	var pg interface{ Field(byte) string }
	if errors.As(err, &pg) {
		state := pg.Field('C')
		return strings.HasPrefix(state, "23") || (strings.HasPrefix(state, "40") && state != "40003")
	}
	var sqlite interface{ Code() int }
	if errors.As(err, &sqlite) {
		switch sqlite.Code() & 0xff {
		case 5, 6, 19: // SQLITE_BUSY, SQLITE_LOCKED, SQLITE_CONSTRAINT
			return true
		}
	}
	return false
}
