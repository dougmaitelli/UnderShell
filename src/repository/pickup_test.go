package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"

	"sshrpg/src/domain"
	"sshrpg/src/persistence"
)

func TestPickupReceipts(t *testing.T) {
	testPickupReceipts(t, persistence.OpenSQLite, filepath.Join(t.TempDir(), "pickup.db"), "PRAGMA busy_timeout=30")
}

func TestPostgreSQLPickupReceipts(t *testing.T) {
	testPickupReceipts(t, persistence.OpenPostgreSQL, postgresTestDSN(t), "SET lock_timeout = '30ms'")
}

func testPickupReceipts(t *testing.T, open func(string) (*persistence.Database, error), source, limit string) {
	database, err := open(source)
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	ctx, db := t.Context(), database.ORM().(*bun.DB)
	r := NewInventoryRepository(db)
	for range 2 {
		inv, err := r.StorePickup(ctx, 1, "credit", "gem", 8)
		if err != nil || inv.Revision != 1 || len(inv.Inventory.Items) != 1 || inv.Inventory.Items[0].Quantity != 1 {
			t.Fatalf("replayed store: inventory=%+v err=%v", inv, err)
		}
		if ok, err := r.ResolvePickup(ctx, "credit"); err != nil || !ok {
			t.Fatalf("credited receipt: %v, %v", ok, err)
		}
	}

	// Fail the statement that adds the item after inserting the receipt.
	if _, err := db.ExecContext(ctx, "ALTER TABLE inventory_items RENAME TO unavailable_items"); err != nil {
		t.Fatal(err)
	}
	if inv, err := r.StorePickup(ctx, 1, "failed", "gem", 8); err == nil || errors.Is(err, domain.ErrPickupUncertain) || inv != nil {
		t.Fatalf("failed statement returned %+v, %v", inv, err)
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE unavailable_items RENAME TO inventory_items"); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.ResolvePickup(ctx, "failed"); err != nil || ok {
		t.Fatalf("rolled back receipt: %v, %v", ok, err)
	}
	if _, err := r.StorePickup(ctx, 1, "failed", "gem", 8); err == nil || errors.Is(err, domain.ErrPickupUncertain) {
		t.Fatalf("late store of canceled receipt: %v", err)
	}

	// On a separate connection the pending credit is invisible to a plain
	// read. The resolver must contend on its unique key instead; use the
	// engine's lock timeout so the interleaving is deterministic.
	db.SetMaxOpenConns(2)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, &conn)
	if _, err := conn.ExecContext(ctx, limit); err != nil {
		t.Fatal(err)
	}
	resolver := NewInventoryRepository(&conn)
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
					t.Errorf("rollback pickup transaction: %v", err)
				}
			}()
			if _, err := tx.ExecContext(ctx, insertPickupReceipt, outcome, true); err != nil {
				t.Fatal(err)
			}
			if _, err := applyEconomyChange(ctx, tx, 1, func(tx bun.Tx) (bool, error) {
				return true, addItems(ctx, tx, 1, "gem", 8, 1)
			}); err != nil {
				t.Fatal(err)
			}
			if ok, err := resolver.ResolvePickup(ctx, outcome); err == nil {
				t.Fatalf("premature resolution: credited=%v", ok)
			}
			credit := outcome == "commit"
			if credit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := resolver.ResolvePickup(ctx, outcome); err != nil || ok != credit {
				t.Fatalf("resolved receipt: %v, %v", ok, err)
			}
		})
	}
	inv, err := r.LoadEconomy(ctx, 1)
	if err != nil || inv.Revision != 2 || len(inv.Inventory.Items) != 1 || inv.Inventory.Items[0].Quantity != 2 {
		t.Fatalf("final inventory=%+v err=%v", inv, err)
	}
}

// Lose the driver response only after a real transaction has committed.
// No application hook or alternate transaction code path is involved.
type lostAckConnector struct{ path string }

func (c lostAckConnector) Driver() driver.Driver { return sqliteshim.Driver() }
func (c lostAckConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.path)
	return lostAckConn{conn}, err
}

type lostAckConn struct{ driver.Conn }

func (c lostAckConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return lostAckTx{tx}, nil
}

type lostAckTx struct{ driver.Tx }

func (tx lostAckTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func TestPickupLostCommitAcknowledgment(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pickup.db")
	database, err := persistence.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	faulty := bun.NewDB(sql.OpenDB(lostAckConnector{path}), sqlitedialect.New())
	closeDatabase(t, faulty)
	pending, err := NewInventoryRepository(faulty).StorePickup(ctx, 1, "lost", "gem", 8)
	if !errors.Is(err, domain.ErrPickupUncertain) || !errors.Is(err, io.ErrUnexpectedEOF) || pending == nil ||
		pending.Revision != 1 || pending.Gold != domain.DefaultStartingGold || len(pending.Inventory.Items) != 1 || pending.Inventory.Items[0].Quantity != 1 {
		t.Fatalf("lost commit acknowledgment returned %+v, %v", pending, err)
	}
	r := NewInventoryRepository(database.ORM())
	bought, err := NewShopRepository(database.ORM()).BuyItem(ctx, 1, "gem", 8, 7)
	if err != nil || bought.Revision != pending.Revision+1 {
		t.Fatalf("purchase during reconciliation: %+v, %v", bought, err)
	}
	if ok, err := r.ResolvePickup(ctx, "lost"); err != nil || !ok {
		t.Fatalf("resolve lost acknowledgment: %v, %v", ok, err)
	}
	replayed, err := r.StorePickup(ctx, 1, "lost", "gem", 8)
	if err != nil || replayed.Revision != bought.Revision || replayed.Gold != domain.DefaultStartingGold-7 ||
		len(replayed.Inventory.Items) != 1 || replayed.Inventory.Items[0].Quantity != 2 {
		t.Fatalf("lost acknowledgment replay: economy=%+v err=%v", replayed, err)
	}
}

func TestPickupCommitConstraintRollback(t *testing.T) {
	ctx := t.Context()
	database, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "pickup.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	db := database.ORM()
	for _, stmt := range []string{
		`CREATE TABLE required_items (item_key TEXT PRIMARY KEY)`,
		`CREATE TABLE deferred_check (item_key TEXT REFERENCES required_items DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER require_item AFTER INSERT ON inventory_items
			BEGIN INSERT INTO deferred_check VALUES (NEW.item_key); END`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	r := NewInventoryRepository(db)
	inv, err := r.StorePickup(ctx, 1, "rejected", "gem", 8)
	var commitErr *transactionCommitError
	if !errors.As(err, &commitErr) || errors.Is(err, domain.ErrPickupUncertain) || inv != nil {
		t.Fatalf("deferred constraint rollback returned %+v, %v", inv, err)
	}
	if ok, err := r.ResolvePickup(ctx, "rejected"); err != nil || ok {
		t.Fatalf("resolved rejected commit: %v, %v", ok, err)
	}
	state, err := r.LoadEconomy(ctx, 1)
	if err != nil || state.Revision != 0 || len(state.Inventory.Items) != 0 {
		t.Fatalf("rolled-back pickup advanced economy: %+v, %v", state, err)
	}
}
