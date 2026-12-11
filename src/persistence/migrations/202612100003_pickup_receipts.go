package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pickup_receipts (
			receipt TEXT PRIMARY KEY NOT NULL,
			credited BOOLEAN NOT NULL
		)`)
		return err
	}, nil)
}
