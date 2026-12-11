package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"sshrpg/src/persistence/entity"
)

// Freeze the original character table: later migrations add columns both to
// existing installations and to databases created by this migration today.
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

func init() {
	Migrations.MustRegister(
		func(ctx context.Context, db *bun.DB) error {
			models := []any{
				(*initialCharacter)(nil),
				(*entity.CharacterLocation)(nil),
				(*entity.CharacterProgress)(nil),
				(*entity.Inventory)(nil),
				(*entity.InventoryItem)(nil),
				(*entity.CharacterQuest)(nil),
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
				Model((*entity.CharacterEquipment)(nil)).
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
