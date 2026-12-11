package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/uptrace/bun"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/entity"
)

var (
	ErrInsufficientGold = errors.New("not enough gold")
	ErrItemNotOwned     = errors.New("item is no longer in the inventory")
	ErrItemEquipped     = errors.New("equipped items cannot be sold")
)

type ShopRepository interface {
	BuyItem(context.Context, int64, string, int, int) (*domain.Economy, error)
	SellItem(context.Context, int64, int, string, int) (*domain.Economy, error)
}

type BunShopRepository struct {
	db bun.IDB
}

func NewShopRepository(db bun.IDB) *BunShopRepository {
	return &BunShopRepository{db: db}
}

func (r *BunShopRepository) BuyItem(ctx context.Context, characterID int64, itemKey string, maxStack, price int) (*domain.Economy, error) {
	if price < 1 {
		return nil, errors.New("buy price must be positive")
	}
	if maxStack < 1 {
		return nil, errors.New("max stack must be at least 1")
	}
	return changeEconomy(ctx, r.db, characterID, "shop purchase", func(tx bun.Tx) (bool, error) {
		if err := changeGold(ctx, tx, characterID, -price); err != nil {
			return false, err
		}
		return true, addItems(ctx, tx, characterID, itemKey, maxStack, 1)
	})
}

func (r *BunShopRepository) SellItem(ctx context.Context, characterID int64, slot int, itemKey string, price int) (*domain.Economy, error) {
	if price < 1 {
		return nil, errors.New("sell price must be positive")
	}
	return changeEconomy(ctx, r.db, characterID, "shop sale", func(tx bun.Tx) (bool, error) {
		stack, err := lockOwnedStack(ctx, tx, characterID, slot, itemKey)
		if err != nil {
			return false, err
		}
		equipped, err := tx.NewSelect().Model((*entity.CharacterEquipment)(nil)).
			Where("character_id = ? AND inventory_slot = ?", characterID, slot).Exists(ctx)
		if err != nil {
			return false, fmt.Errorf("check sold equipment: %w", err)
		}
		if equipped {
			return false, ErrItemEquipped
		}
		if err := removeStackUnits(ctx, tx, stack, 1); err != nil {
			return false, err
		}
		return true, changeGold(ctx, tx, characterID, price)
	})
}

func changeGold(ctx context.Context, tx bun.Tx, characterID int64, delta int) error {
	progress := &entity.CharacterProgress{CharacterID: characterID, Level: 1, Gold: domain.DefaultStartingGold}
	if _, err := tx.NewInsert().Model(progress).Ignore().Exec(ctx); err != nil {
		return fmt.Errorf("initialize character progress: %w", err)
	}
	q := tx.NewUpdate().Model(progress).Set("gold = gold + ?", delta).WherePK()
	if delta < 0 {
		q = q.Where("gold >= ?", -delta)
	}
	result, err := q.Exec(ctx)
	if err != nil {
		return fmt.Errorf("update character gold: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated balance count: %w", err)
	}
	if n == 0 {
		return ErrInsufficientGold
	}
	return nil
}
