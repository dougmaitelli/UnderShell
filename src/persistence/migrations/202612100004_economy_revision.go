package migrations

import (
	"context"
	"errors"
	"slices"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			// SQLite does not support ADD COLUMN IF NOT EXISTS. Bun may rerun
			// this migration after a crash between DDL and version recording.
			rows, err := tx.QueryContext(ctx, "SELECT * FROM inventories LIMIT 0")
			if err != nil {
				return err
			}
			columns, err := rows.Columns()
			if err := errors.Join(err, rows.Close()); err != nil {
				return err
			}
			if slices.Contains(columns, "revision") {
				return nil
			}
			_, err = tx.ExecContext(ctx, "ALTER TABLE inventories ADD COLUMN revision BIGINT NOT NULL DEFAULT 0 CHECK (revision >= 0)")
			return err
		})
	}, nil)
}
