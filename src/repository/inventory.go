package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/entity"
)

type InventoryRepository interface {
	FindOrCreate(context.Context, int64) (*domain.Inventory, error)
	LoadEconomy(context.Context, int64) (*domain.Economy, error)
	AddItem(context.Context, int64, string, int) (*domain.Economy, error)
	AddItems(context.Context, int64, string, int, int) (*domain.Economy, error)
	StorePickup(ctx context.Context, characterID int64, receipt, itemKey string, maxStack int) (*domain.Economy, error)
	ResolvePickup(ctx context.Context, receipt string) (credited bool, err error)
	ConsumeItem(context.Context, int64, int, string) (*domain.Economy, error)
	Equip(context.Context, int64, int, string, string) (*domain.Economy, error)
	Unequip(context.Context, int64, string) (*domain.Economy, error)
}

func (r *BunInventoryRepository) AddItem(
	ctx context.Context,
	characterID int64,
	itemKey string,
	maxStack int,
) (*domain.Economy, error) {
	return r.AddItems(ctx, characterID, itemKey, maxStack, 1)
}

func (r *BunInventoryRepository) AddItems(
	ctx context.Context,
	characterID int64,
	itemKey string,
	maxStack int,
	quantity int,
) (*domain.Economy, error) {
	if maxStack < 1 {
		return nil, errors.New("max stack must be at least 1")
	}
	if quantity < 1 {
		return nil, errors.New("quantity must be at least 1")
	}
	return changeEconomy(ctx, r.db, characterID, "add inventory items", func(tx bun.Tx) (bool, error) {
		return true, addItems(ctx, tx, characterID, itemKey, maxStack, quantity)
	})
}

func addItems(
	ctx context.Context,
	db bun.Tx,
	characterID int64,
	itemKey string,
	maxStack int,
	quantity int,
) error {
	for quantity > 0 {
		stack := &entity.InventoryItem{}
		err := lockForUpdate(db.NewSelect().
			Model(stack).
			Where("character_id = ?", characterID).
			Where("item_key = ?", itemKey).
			Where("quantity < ?", maxStack).
			Order("slot ASC").
			Limit(1), db).Scan(ctx)
		if err == nil {
			added := min(quantity, maxStack-stack.Quantity)
			result, err := incrementInventoryStack(
				db, characterID, stack.Slot, added,
			).
				Where("quantity = ?", stack.Quantity).
				Where("quantity + ? <= ?", added, maxStack).
				Exec(ctx)
			if err != nil {
				return fmt.Errorf("increase inventory item: %w", err)
			}
			if err := requireOneRow(result, "increase inventory item"); err != nil {
				return err
			}
			quantity -= added
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find inventory stack: %w", err)
		}
		var nextSlot int
		if err := db.NewSelect().
			Model((*entity.InventoryItem)(nil)).
			ColumnExpr("COALESCE(MAX(slot), 0) + 1").
			Where("character_id = ?", characterID).
			Scan(ctx, &nextSlot); err != nil {
			return fmt.Errorf("find next inventory slot: %w", err)
		}
		added := min(quantity, maxStack)
		stack = &entity.InventoryItem{
			CharacterID: characterID,
			Slot:        nextSlot, ItemKey: itemKey, Quantity: added,
		}
		if _, err := db.NewInsert().Model(stack).Exec(ctx); err != nil {
			return fmt.Errorf("add inventory item: %w", err)
		}
		quantity -= added
	}
	return nil
}

func lockInventory(ctx context.Context, db bun.Tx, characterID int64) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO inventories (character_id, created_at) VALUES (?, ?)
		ON CONFLICT (character_id) DO NOTHING`, characterID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("create inventory for lock: %w", err)
	}
	// The INSERT already holds SQLite's write lock (even on conflict).
	// PostgreSQL needs an explicit row lock when the container exists.
	if db.Dialect().Name() == dialect.PG {
		var id int64
		if err := db.QueryRowContext(ctx, "SELECT character_id FROM inventories WHERE character_id = ? FOR UPDATE", characterID).Scan(&id); err != nil {
			return fmt.Errorf("lock inventory: %w", err)
		}
	}
	return nil
}

func incrementInventoryStack(
	db bun.IDB,
	characterID int64,
	slot int,
	quantity int,
) *bun.UpdateQuery {
	return db.NewUpdate().
		Table("inventory_items").
		Set("quantity = quantity + ?", quantity).
		Where("character_id = ?", characterID).
		Where("slot = ?", slot)
}

type BunInventoryRepository struct {
	db bun.IDB
}

func NewInventoryRepository(db bun.IDB) *BunInventoryRepository {
	return &BunInventoryRepository{db: db}
}

func (r *BunInventoryRepository) ConsumeItem(
	ctx context.Context,
	characterID int64,
	slot int,
	itemKey string,
) (*domain.Economy, error) {
	return changeEconomy(ctx, r.db, characterID, "consume inventory item", func(tx bun.Tx) (bool, error) {
		stack, err := lockOwnedStack(ctx, tx, characterID, slot, itemKey)
		if err != nil {
			return false, err
		}
		return true, removeStackUnits(ctx, tx, stack, 1)
	})
}

// Callers hold the character's inventory lock before taking a stack lock.
func lockOwnedStack(ctx context.Context, tx bun.Tx, characterID int64, slot int, itemKey string) (*entity.InventoryItem, error) {
	stack := new(entity.InventoryItem)
	err := lockForUpdate(tx.NewSelect().
		Model(stack).
		Where("character_id = ?", characterID).
		Where("slot = ?", slot).
		Where("item_key = ?", itemKey), tx).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrItemNotOwned
	}
	if err != nil {
		return nil, fmt.Errorf("find inventory item: %w", err)
	}
	return stack, nil
}

// Remove units from a locked stack without leaving a zero-quantity row.
func removeStackUnits(ctx context.Context, tx bun.Tx, stack *entity.InventoryItem, units int) error {
	var result sql.Result
	var err error
	if units == stack.Quantity {
		result, err = tx.NewDelete().Model(stack).WherePK().
			Where("quantity = ?", stack.Quantity).Exec(ctx)
	} else {
		result, err = tx.NewUpdate().Model(stack).WherePK().
			Set("quantity = quantity - ?", units).
			Where("quantity = ?", stack.Quantity).Exec(ctx)
	}
	if err != nil {
		return fmt.Errorf("remove inventory units: %w", err)
	}
	return requireOneRow(result, "remove inventory units")
}

func (r *BunInventoryRepository) Equip(
	ctx context.Context,
	characterID int64,
	inventorySlot int,
	itemKey string,
	equipmentSlot string,
) (*domain.Economy, error) {
	if equipmentSlot == "" {
		return nil, errors.New("equipment slot is required")
	}
	return changeEconomy(ctx, r.db, characterID, "equip inventory item", func(tx bun.Tx) (bool, error) {
		if _, err := lockOwnedStack(ctx, tx, characterID, inventorySlot, itemKey); err != nil {
			return false, err
		}
		// Free the item's old slot, but leave an already correct assignment
		// alone so a replay does not advance the revision.
		if _, err := tx.NewDelete().Model((*entity.CharacterEquipment)(nil)).
			Where("character_id = ? AND inventory_slot = ? AND equipment_slot <> ?", characterID, inventorySlot, equipmentSlot).
			Exec(ctx); err != nil {
			return false, fmt.Errorf("clear previous item assignment: %w", err)
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO character_equipment (character_id, equipment_slot, inventory_slot)
			VALUES (?, ?, ?) ON CONFLICT (character_id, equipment_slot) DO UPDATE
			SET inventory_slot = EXCLUDED.inventory_slot WHERE character_equipment.inventory_slot <> EXCLUDED.inventory_slot`,
			characterID, equipmentSlot, inventorySlot)
		if err != nil {
			return false, fmt.Errorf("equip inventory item: %w", err)
		}
		n, err := result.RowsAffected()
		return n != 0, err
	})
}

func (r *BunInventoryRepository) Unequip(
	ctx context.Context,
	characterID int64,
	equipmentSlot string,
) (*domain.Economy, error) {
	return changeEconomy(ctx, r.db, characterID, "unequip inventory item", func(tx bun.Tx) (bool, error) {
		result, err := tx.NewDelete().Model((*entity.CharacterEquipment)(nil)).
			Where("character_id = ? AND equipment_slot = ?", characterID, equipmentSlot).Exec(ctx)
		if err != nil {
			return false, fmt.Errorf("unequip inventory item: %w", err)
		}
		n, err := result.RowsAffected()
		return n != 0, err
	})
}

func (r *BunInventoryRepository) FindOrCreate(
	ctx context.Context,
	characterID int64,
) (*domain.Inventory, error) {
	var inventory *domain.Inventory
	err := runEconomicTransaction(ctx, r.db, "find inventory", func(tx bun.Tx) error {
		if err := lockInventory(ctx, tx, characterID); err != nil {
			return err
		}
		var err error
		inventory, err = readInventory(ctx, tx, characterID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return inventory, nil
}

func readInventory(ctx context.Context, tx bun.Tx, characterID int64) (*domain.Inventory, error) {
	inventory := &domain.Inventory{CharacterID: characterID}
	if err := tx.NewSelect().Table("inventory_items").Column("slot", "item_key", "quantity").
		Where("character_id = ?", characterID).Order("slot ASC").Scan(ctx, &inventory.Items); err != nil {
		return nil, fmt.Errorf("find inventory items: %w", err)
	}
	if err := tx.NewSelect().Table("character_equipment").Column("equipment_slot", "inventory_slot").
		Where("character_id = ?", characterID).Order("equipment_slot ASC").Scan(ctx, &inventory.Equipment); err != nil {
		return nil, fmt.Errorf("find equipped items: %w", err)
	}
	return inventory, nil
}
