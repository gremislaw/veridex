package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/dekhovalyg/veridex/config"
	"github.com/dekhovalyg/veridex/internal/repo/postgres"
	"github.com/dekhovalyg/veridex/pkg/logger"
)

const migrateTimeout = 2 * time.Minute

// RunMigrate создаёт схему цепочки и накатывает в неё миграции
func RunMigrate(cfg *config.Config) error {
	log := logger.New(cfg.Log.Level)
	ctx, cancel := context.WithTimeout(context.Background(), migrateTimeout)
	defer cancel()

	applied, err := postgres.Migrate(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return err
	}
	log.Info("migrations applied", slog.String("schema", cfg.PG.Schema), slog.Int("applied", applied))
	return nil
}
