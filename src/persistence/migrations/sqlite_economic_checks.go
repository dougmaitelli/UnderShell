package migrations

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"
)

func migrateSQLiteEconomicChecks(ctx context.Context, db *bun.DB) error {
	return rebuildSQLiteTables(ctx, db, func(ctx context.Context, tx bun.Tx) error {
		if err := validateEconomicRows(ctx, tx); err != nil {
			return err
		}
		if err := addSQLiteChecks(ctx, tx, "character_progress", progressBounds); err != nil {
			return fmt.Errorf("add economic checks to character_progress: %w", err)
		}
		if err := addSQLiteChecks(ctx, tx, "inventory_items", []string{quantityBound}); err != nil {
			return fmt.Errorf("add economic checks to inventory_items: %w", err)
		}
		return nil
	})
}

func rebuildSQLiteTables(ctx context.Context, db *bun.DB, rebuild func(context.Context, bun.Tx) error) (err error) {
	// These PRAGMAs belong to a connection, not a transaction. In particular,
	// changing foreign_keys inside the transaction would silently do nothing:
	// dropping inventory_items would then cascade to character_equipment.
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	var foreignKeys, legacyAlter int
	if err := conn.QueryRowContext(ctx, `SELECT foreign_keys, legacy_alter_table
		FROM pragma_foreign_keys, pragma_legacy_alter_table`).Scan(&foreignKeys, &legacyAlter); err != nil {
		return err
	}
	defer func() {
		_, restoreErr := conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf(
			"PRAGMA foreign_keys=%d; PRAGMA legacy_alter_table=%d", foreignKeys, legacyAlter))
		if restoreErr != nil {
			// Never return a connection with altered settings to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, fmt.Errorf("restore SQLite connection settings: %w", restoreErr))
		}
	}()
	// Legacy rename semantics leave references in views, triggers on other
	// tables, and foreign keys alone during the drop/rename swap.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF; PRAGMA legacy_alter_table=ON"); err != nil {
		return err
	}
	return conn.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := rebuild(ctx, tx); err != nil {
			return err
		}
		var broken bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
			return err
		}
		if broken {
			return errors.New("foreign key violation after upgrading economic checks")
		}
		return nil
	})
}

func addSQLiteChecks(ctx context.Context, tx bun.Tx, table string, bounds []string) error {
	var ddl string
	if err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&ddl); err != nil {
		return err
	}
	var missing []string
	foldedDDL := strings.ToLower(ddl)
	for _, bound := range bounds {
		// Both the original Bun field tags and this migration emit this spelling.
		check := "CHECK (" + bound + ")"
		if !strings.Contains(foldedDDL, strings.ToLower(check)) {
			missing = append(missing, check)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	var dependentDDL []string
	if err := tx.NewRaw(`SELECT sql FROM sqlite_schema WHERE tbl_name = ?
		AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY rowid`, table).Scan(ctx, &dependentDDL); err != nil {
		return err
	}
	// Reuse the actual column definitions, defaults and keys. Only the table
	// name and the checks change. Explicitly copy rowids as well as data.
	open, close := strings.IndexByte(ddl, '('), strings.LastIndexByte(ddl, ')')
	if open < 0 || close <= open {
		return fmt.Errorf("unexpected CREATE TABLE statement: %s", ddl)
	}
	var columns string
	if err := tx.QueryRowContext(ctx, `SELECT group_concat(printf('"%w"', name), ', ')
		FROM pragma_table_info(?)`, table).Scan(&columns); err != nil {
		return err
	}
	columns = "rowid, " + columns
	const replacement = "economic_checks_replacement"
	for _, stmt := range []string{
		"CREATE TABLE " + replacement + " " + ddl[open:close] + ", " + strings.Join(missing, ", ") + ddl[close:],
		"INSERT INTO " + replacement + " (" + columns + ") SELECT " + columns + " FROM " + table,
		"DROP TABLE " + table,
		"ALTER TABLE " + replacement + " RENAME TO " + table,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	for _, stmt := range dependentDDL {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
