package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/dekhovalyg/veridex/config"
	"github.com/dekhovalyg/veridex/migrations"
	"github.com/dekhovalyg/veridex/pkg/logger"
)

const migrateTimeout = 2 * time.Minute

// RunMigrate создаёт схему цепочки и накатывает в неё миграции. SQL миграций
// написан без имени схемы, поэтому таблицы, включая служебную таблицу goose,
// попадают в схему из search_path
func RunMigrate(cfg *config.Config) error {
	log := logger.New(cfg.Log.Level)
	ctx, cancel := context.WithTimeout(context.Background(), migrateTimeout)
	defer cancel()

	applied, err := Migrate(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return err
	}
	log.Info("migrations applied", slog.String("schema", cfg.PG.Schema), slog.Int("applied", applied))
	return nil
}

// Migrate - то же для тестов: создаёт схему и возвращает число применённых миграций
func Migrate(ctx context.Context, dsn, schema string) (int, error) {
	db, err := sql.Open("pgx", withSearchPath(dsn, schema))
	if err != nil {
		return 0, fmt.Errorf("Migrate open: %w", err)
	}
	defer db.Close()

	// имя схемы проверено config.ValidateSchema, поэтому подстановка безопасна
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema); err != nil {
		return 0, fmt.Errorf("Migrate create schema: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		return 0, fmt.Errorf("Migrate provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return 0, fmt.Errorf("Migrate up: %w", err)
	}
	return len(results), nil
}

func withSearchPath(dsn, schema string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
