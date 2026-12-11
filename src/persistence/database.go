package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/driver/sqliteshim"
	"github.com/uptrace/bun/migrate"

	"sshrpg/src/persistence/migrations"
)

type Database struct {
	sql *sql.DB
	orm *bun.DB
}

// OpenSQLite opens a local database file, never a PostgreSQL connection.
func OpenSQLite(path string) (*Database, error) {
	if path == "" || strings.Contains(path, "://") {
		return nil, errors.New("DATABASE_PATH must be a SQLite filesystem path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create SQLite data directory: %w", err)
	}
	sqlDB, err := sql.Open(
		sqliteshim.ShimName,
		path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)",
	)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := sqlDB.Ping(); err != nil {
		return nil, errors.Join(
			fmt.Errorf("ping sqlite: %w", err),
			sqlDB.Close(),
		)
	}

	database := &Database{
		sql: sqlDB,
		orm: bun.NewDB(sqlDB, sqlitedialect.New()),
	}
	if err := database.applyMigrations(context.Background()); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return database, nil
}

// OpenPostgreSQL accepts only hierarchical PostgreSQL URLs. Do not include
// the DSN or its parser errors in diagnostics: both can contain credentials.
func OpenPostgreSQL(dsn string) (*Database, error) {
	scheme, _, found := strings.Cut(dsn, "://")
	if !found || (!strings.EqualFold(scheme, "postgres") && !strings.EqualFold(scheme, "postgresql")) {
		return nil, errors.New("DATABASE_URL must start with postgres:// or postgresql://")
	}
	// pgdriver silently ignores malformed query parameters via url.URL.Query.
	if _, query, found := strings.Cut(dsn, "?"); found {
		if _, err := url.ParseQuery(query); err != nil {
			return nil, errors.New("invalid DATABASE_URL query parameters")
		}
	}
	if strings.Contains(dsn, "#") {
		return nil, errors.New("DATABASE_URL must not contain a fragment")
	}
	connector, err := pgdriver.NewDriver().OpenConnector(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL DATABASE_URL: check URL syntax and connection options")
	}
	sqlDB := sql.OpenDB(connector)
	sqlDB.SetMaxOpenConns(20)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		return nil, errors.Join(
			fmt.Errorf("ping PostgreSQL: %w", err),
			sqlDB.Close(),
		)
	}

	database := &Database{
		sql: sqlDB,
		orm: bun.NewDB(sqlDB, pgdialect.New()),
	}
	if err := database.applyMigrations(context.Background()); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return database, nil
}

func (d *Database) ORM() bun.IDB {
	return d.orm
}

func (d *Database) Close() error {
	if d.orm != nil {
		return d.orm.Close()
	}
	if d.sql != nil {
		return d.sql.Close()
	}
	return nil
}

func (d *Database) applyMigrations(ctx context.Context) error {
	migrator := migrate.NewMigrator(
		d.orm,
		migrations.Migrations,
		migrate.WithMarkAppliedOnSuccess(true),
	)
	if err := migrator.Init(ctx); err != nil {
		return fmt.Errorf("initialize database migrations: %w", err)
	}
	if _, err := migrator.Migrate(ctx); err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}
	return nil
}
