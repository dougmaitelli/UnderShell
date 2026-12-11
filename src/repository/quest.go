package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/entity"
	"sshrpg/src/quest"
)

var (
	ErrQuestNotActive       = errors.New("quest is not active")
	ErrQuestItemsIncomplete = errors.New("quest items are incomplete")
)

type AcceptQuestParams struct {
	CharacterID int64
	QuestID     string
	GiverID     string
}

type QuestRepository interface {
	FindByCharacter(context.Context, int64) ([]domain.CharacterQuest, error)
	Accept(context.Context, AcceptQuestParams) (*domain.Economy, error)
	Complete(context.Context, int64, *quest.Definition) (*domain.Economy, error)
}

type BunQuestRepository struct {
	db bun.IDB
}

func NewQuestRepository(db bun.IDB) *BunQuestRepository {
	return &BunQuestRepository{db: db}
}

func (r *BunQuestRepository) FindByCharacter(
	ctx context.Context,
	characterID int64,
) ([]domain.CharacterQuest, error) {
	var quests []domain.CharacterQuest
	if err := r.db.NewSelect().Table("character_quests").
		Column("quest_id", "giver_id", "status", "accepted_at", "completed_at").
		Where("character_id = ?", characterID).
		Order("accepted_at ASC", "quest_id ASC").
		Scan(ctx, &quests); err != nil {
		return nil, fmt.Errorf("find character quests: %w", err)
	}
	return quests, nil
}

func (r *BunQuestRepository) Accept(
	ctx context.Context,
	params AcceptQuestParams,
) (*domain.Economy, error) {
	return changeEconomy(ctx, r.db, params.CharacterID, "accept quest", func(tx bun.Tx) (bool, error) {
		record := &entity.CharacterQuest{
			CharacterID: params.CharacterID, QuestID: params.QuestID, GiverID: params.GiverID,
			Status: string(domain.QuestActive), AcceptedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		result, err := tx.NewInsert().Model(record).On("CONFLICT (character_id, quest_id) DO NOTHING").Exec(ctx)
		if err != nil {
			return false, fmt.Errorf("accept quest: %w", err)
		}
		n, err := result.RowsAffected()
		return n != 0, err
	})
}

func (r *BunQuestRepository) Complete(
	ctx context.Context,
	characterID int64,
	definition *quest.Definition,
) (*domain.Economy, error) {
	return changeEconomy(ctx, r.db, characterID, "quest completion", func(tx bun.Tx) (bool, error) {
		record := &entity.CharacterQuest{
			CharacterID: characterID,
			QuestID:     definition.ID,
		}
		err := lockForUpdate(tx.NewSelect().Model(record).WherePK(), tx).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrQuestNotActive
		}
		if err != nil {
			return false, fmt.Errorf("find active quest: %w", err)
		}
		if record.Status != string(domain.QuestActive) {
			return false, ErrQuestNotActive
		}

		stacks := make([]entity.InventoryItem, 0)
		if err := lockForUpdate(tx.NewSelect().
			Model(&stacks).
			Where("character_id = ?", characterID).
			Where("item_key = ?", definition.Objective.Item.ID).
			Order("slot ASC"), tx).Scan(ctx); err != nil {
			return false, fmt.Errorf("find quest items: %w", err)
		}
		total := 0
		for _, stack := range stacks {
			total += stack.Quantity
		}
		if total < definition.Objective.Quantity {
			return false, ErrQuestItemsIncomplete
		}

		// Claim completion before consuming items or awarding gold. The status
		// predicate is the durable single-winner gate even without row locks.
		record.Status = string(domain.QuestCompleted)
		record.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
		result, err := tx.NewUpdate().
			Model(record).
			Column("status", "completed_at").
			WherePK().
			Where("status = ?", domain.QuestActive).
			Exec(ctx)
		if err != nil {
			return false, fmt.Errorf("claim quest completion: %w", err)
		}
		if err := requireOneRow(result, "claim quest completion"); err != nil {
			return false, ErrQuestNotActive
		}

		remaining := definition.Objective.Quantity
		for index := range stacks {
			stack := &stacks[index]
			if remaining == 0 {
				break
			}
			units := min(stack.Quantity, remaining)
			if err := removeStackUnits(ctx, tx, stack, units); err != nil {
				return false, err
			}
			remaining -= units
		}

		if definition.Reward.Gold > 0 {
			return true, changeGold(ctx, tx, characterID, definition.Reward.Gold)
		}
		return true, nil
	})
}
