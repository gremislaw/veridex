package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/handler"
	"github.com/gremislaw/veridex/internal/repo/postgres"
	"github.com/gremislaw/veridex/pkg/httpserver"
	"github.com/gremislaw/veridex/pkg/logger"
	pgpkg "github.com/gremislaw/veridex/pkg/postgres"
)

// RunAPI поднимает REST API над схемой цепочки и работает до сигнала остановки
func RunAPI(cfg *config.Config) error {
	if err := cfg.ValidateSchema(); err != nil {
		return fmt.Errorf("RunAPI config: %w", err)
	}
	log := logger.New(cfg.Log.Level)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := pgpkg.New(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return fmt.Errorf("RunAPI db: %w", err)
	}
	defer db.Close()

	h := handler.New(postgres.NewChainStore(db.Pool), postgres.NewLogReader(db.Pool), log)
	srv := httpserver.New(h.Router(), cfg.HTTP.Addr)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	log.Info("api started", slog.String("addr", cfg.HTTP.Addr), slog.String("schema", cfg.PG.Schema))

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("RunAPI serve: %w", err)
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		return fmt.Errorf("RunAPI shutdown: %w", err)
	}
	log.Info("api stopped")
	return nil
}
