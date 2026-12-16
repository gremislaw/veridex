package app

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/repo/postgres"
	"github.com/gremislaw/veridex/migrations"
	rwmigrations "github.com/gremislaw/veridex/migrations/reorgwatch"
	"github.com/gremislaw/veridex/pkg/logger"
)

const migrateTimeout = 2 * time.Minute

// Наборы миграций cmd/migrate
const (
	MigrationSetChain      = "chain"
	MigrationSetReorgwatch = "reorgwatch"
)

// RunMigrate создаёт схему и накатывает в неё выбранный набор миграций
func RunMigrate(cfg *config.Config, set string) error {
	var fsys fs.FS
	switch set {
	case MigrationSetChain, "":
		fsys = migrations.FS
	case MigrationSetReorgwatch:
		fsys = rwmigrations.FS
	default:
		return fmt.Errorf("RunMigrate: неизвестный набор %q (chain, reorgwatch)", set)
	}

	log := logger.New(cfg.Log.Level)
	ctx, cancel := context.WithTimeout(context.Background(), migrateTimeout)
	defer cancel()

	applied, err := postgres.MigrateFS(ctx, cfg.DSN(), cfg.PG.Schema, fsys)
	if err != nil {
		return err
	}
	log.Info("migrations applied", slog.String("set", set), slog.String("schema", cfg.PG.Schema), slog.Int("applied", applied))
	return nil
}
