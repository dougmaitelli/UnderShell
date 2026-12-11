package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"sshrpg/src/domain"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, migrateCharacterNameKeys)
	}, nil)
}

func migrateCharacterNameKeys(ctx context.Context, tx bun.Tx) error {
	// Bun records the version after our transaction commits. A restart in
	// between must be able to run the migration again without adding the column twice.
	rows, err := tx.QueryContext(ctx, "SELECT * FROM characters LIMIT 0")
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if err := errors.Join(err, rows.Close()); err != nil {
		return err
	}
	if !slices.Contains(columns, "name_key") {
		// Equality of canonical keys is byte-for-byte, not locale dependent.
		column := `name_key TEXT COLLATE "C" NOT NULL DEFAULT ''`
		if tx.Dialect().Name() == dialect.SQLite {
			column = `name_key TEXT COLLATE BINARY NOT NULL DEFAULT ''`
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE characters ADD COLUMN "+column); err != nil {
			return fmt.Errorf("add character name key: %w", err)
		}
	}

	const batchSize = 256
	var batch []struct {
		ID   int64
		Name string
	}
	for {
		q := tx.NewSelect().Table("characters").Column("id", "name").Order("id").Limit(batchSize)
		if len(batch) != 0 {
			q = q.Where("id > ?", batch[len(batch)-1].ID)
		}
		if err := q.Scan(ctx, &batch); err != nil {
			return fmt.Errorf("load character names: %w", err)
		}
		for _, c := range batch {
			key := domain.CharacterNameKey(c.Name)
			if key == "" {
				return fmt.Errorf("character ID %d has an empty name key; rename it before retrying", c.ID)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE characters SET name_key = ? WHERE id = ?", key, c.ID); err != nil {
				return fmt.Errorf("backfill character ID %d: %w", c.ID, err)
			}
		}
		if len(batch) < batchSize {
			break
		}
	}

	var idA, idB int64
	var nameA, nameB string
	err = tx.QueryRowContext(ctx, `SELECT a.id, a.name, b.id, b.name FROM (
		SELECT MIN(id) AS first_id, MAX(id) AS last_id FROM characters
		GROUP BY name_key HAVING COUNT(*) > 1 LIMIT 1
	) AS collision JOIN characters AS a ON a.id = collision.first_id
	JOIN characters AS b ON b.id = collision.last_id`).Scan(&idA, &nameA, &idB, &nameB)
	switch {
	case err == nil:
		return fmt.Errorf("character name collision: ID %d (%q) and ID %d (%q); give them distinct names before retrying", idA, nameA, idB, nameB)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("check character name collisions: %w", err)
	}

	if _, err := tx.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS characters_name_key_unique ON characters (name_key)"); err != nil {
		return fmt.Errorf("index canonical character names: %w", err)
	}
	// Older clients that omit the new key must not be able to register an
	// unreachable character. SQLite cannot drop the temporary ADD COLUMN default.
	if tx.Dialect().Name() == dialect.SQLite {
		_, err = tx.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS characters_require_name_key
			BEFORE INSERT ON characters WHEN NEW.name_key = ''
			BEGIN SELECT RAISE(ABORT, 'character name key is required'); END`)
	} else {
		_, err = tx.ExecContext(ctx, "ALTER TABLE characters ALTER COLUMN name_key DROP DEFAULT")
	}
	if err != nil {
		return fmt.Errorf("require character name key: %w", err)
	}
	_, err = tx.ExecContext(ctx, "DROP INDEX IF EXISTS characters_name_ci_unique")
	return err
}
