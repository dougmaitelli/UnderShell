package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// These definitions describe the historical baseline, not today's entities.
// Schema changes belong in later migrations so existing saves receive them too.
type initialCharacter struct {
	bun.BaseModel `bun:"table:characters,alias:character"`

	ID             int64  `bun:"id,pk,autoincrement"`
	KeyFingerprint string `bun:"key_fingerprint,notnull,unique"`
	PublicKeyType  string `bun:"public_key_type,notnull"`
	PublicKey      string `bun:"public_key,notnull"`
	Name           string `bun:"name,notnull"`
	Role           string `bun:"role,notnull,default:'user',type:TEXT CHECK (role IN ('user', 'moderator', 'admin'))"`
	Banned         bool   `bun:"banned,notnull,default:false"`
	CreatedAt      string `bun:"created_at,notnull"`
	LastSeenAt     string `bun:"last_seen_at,notnull"`
}

type initialLocation struct {
	bun.BaseModel `bun:"table:character_locations"`

	CharacterID int64  `bun:"character_id,pk"`
	AreaID      string `bun:"area_id,notnull"`
	X           int    `bun:"x,notnull"`
	Y           int    `bun:"y,notnull"`
	UpdatedAt   string `bun:"updated_at,notnull"`
}

type initialProgress struct {
	bun.BaseModel `bun:"table:character_progress"`

	CharacterID int64 `bun:"character_id,pk"`
	Level       int   `bun:"level,notnull"`
	Experience  int64 `bun:"experience,notnull"`
	SkillPoints int   `bun:"skill_points,notnull"`
	Attack      int   `bun:"attack,notnull,default:0"`
	Defense     int   `bun:"defense,notnull,default:0"`
	Vitality    int   `bun:"vitality,notnull,default:0"`
	Gold        int   `bun:"gold,notnull,default:100"`
}

type initialInventory struct {
	bun.BaseModel `bun:"table:inventories"`

	CharacterID int64  `bun:"character_id,pk"`
	CreatedAt   string `bun:"created_at,notnull"`
}

type initialItem struct {
	bun.BaseModel `bun:"table:inventory_items"`

	CharacterID int64  `bun:"character_id,pk"`
	Slot        int    `bun:"slot,pk"`
	ItemKey     string `bun:"item_key,notnull"`
	Quantity    int    `bun:"quantity,notnull"`
}

type initialEquipment struct {
	bun.BaseModel `bun:"table:character_equipment"`

	CharacterID   int64  `bun:"character_id,pk,unique:character_equipment_inventory"`
	EquipmentSlot string `bun:"equipment_slot,pk"`
	InventorySlot int    `bun:"inventory_slot,notnull,unique:character_equipment_inventory"`
}

type initialQuest struct {
	bun.BaseModel `bun:"table:character_quests"`

	CharacterID int64  `bun:"character_id,pk"`
	QuestID     string `bun:"quest_id,pk"`
	GiverID     string `bun:"giver_id,notnull"`
	Status      string `bun:"status,notnull"`
	AcceptedAt  string `bun:"accepted_at,notnull"`
	CompletedAt string `bun:"completed_at,nullzero"`
}

func init() {
	Migrations.MustRegister(
		func(ctx context.Context, db *bun.DB) error {
			models := []any{
				(*initialCharacter)(nil),
				(*initialLocation)(nil),
				(*initialProgress)(nil),
				(*initialInventory)(nil),
				(*initialItem)(nil),
				(*initialQuest)(nil),
			}
			for _, model := range models {
				if _, err := db.NewCreateTable().
					Model(model).
					IfNotExists().
					Exec(ctx); err != nil {
					return fmt.Errorf("create initial schema: %w", err)
				}
			}
			if _, err := db.NewCreateTable().
				Model((*initialEquipment)(nil)).
				IfNotExists().
				ForeignKey(
					"(character_id, inventory_slot) REFERENCES inventory_items (character_id, slot) ON DELETE CASCADE",
				).
				Exec(ctx); err != nil {
				return fmt.Errorf("create initial character equipment schema: %w", err)
			}
			if _, err := db.NewCreateIndex().
				Index("characters_name_ci_unique").
				Table("characters").
				ColumnExpr("LOWER(name)").
				Unique().
				IfNotExists().
				Exec(ctx); err != nil {
				return fmt.Errorf(
					"create case-insensitive character name index: %w",
					err,
				)
			}
			return nil
		},
		nil,
	)
}
