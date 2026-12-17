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
	"github.com/gremislaw/veridex/internal/adapter/rpc"
	"github.com/gremislaw/veridex/internal/adapter/source"
	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/metrics"
	"github.com/gremislaw/veridex/internal/repo/postgres"
	"github.com/gremislaw/veridex/internal/usecase/syncer"
	"github.com/gremislaw/veridex/internal/worker"
	"github.com/gremislaw/veridex/pkg/httpserver"
	"github.com/gremislaw/veridex/pkg/logger"
	pgpkg "github.com/gremislaw/veridex/pkg/postgres"
)

const lockPollInterval = 2 * time.Second

// RunIndexer собирает индексатор одной цепочки и работает до сигнала остановки,
// потери блокировки писателя или аварийной остановки (Halted)
func RunIndexer(cfg *config.Config) error {
	if err := cfg.ValidateIndexer(); err != nil {
		return fmt.Errorf("RunIndexer config: %w", err)
	}
	log := logger.New(cfg.Log.Level)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := pgpkg.New(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return fmt.Errorf("RunIndexer db: %w", err)
	}
	defer db.Close()

	filter, err := cfg.LogFilter()
	if err != nil {
		return fmt.Errorf("RunIndexer filter: %w", err)
	}
	level, err := entity.ParseVerificationLevel(cfg.Verify.Level)
	if err != nil {
		return fmt.Errorf("RunIndexer level: %w", err)
	}

	// Пока используется первый адрес из RPC_URLS; кворум провайдеров — отдельная задача
	client, err := rpc.New(rpc.Config{
		URL:        cfg.RPC.URLs[0],
		Timeout:    cfg.RPC.Timeout,
		BatchLimit: cfg.RPC.BatchLimit,
		RateLimit:  cfg.RPC.RateLimit,
		MaxRetries: cfg.RPC.MaxRetries,
		RetryBase:  cfg.RPC.RetryBase,
		RetryMax:   cfg.RPC.RetryMax,
	})
	if err != nil {
		return fmt.Errorf("RunIndexer rpc: %w", err)
	}

	src, level, err := newSource(ctx, log, client, level, filter, cfg)
	if err != nil {
		return err
	}
	log.Info("verification level", slog.String("level", level.String()))

	lock, err := postgres.AcquireWriterLock(ctx, db.Pool, cfg.PG.Schema, lockPollInterval, func() {
		log.Info("waiting for writer lock", slog.String("schema", cfg.PG.Schema))
	})
	if err != nil {
		return fmt.Errorf("RunIndexer lock: %w", err)
	}
	defer lock.Release()

	reg := metrics.NewRegistry()
	m := metrics.NewIndexer(reg, cfg.PG.Schema)

	kind, n, err := config.ParseStart(cfg.Sync.Start)
	if err != nil {
		return fmt.Errorf("RunIndexer start: %w", err)
	}
	start := syncer.Start{Number: n}
	switch kind {
	case config.StartNumber:
		start.Mode = syncer.StartAt
	case config.StartLatest:
		start.Mode, start.Offset = syncer.StartLatest, n
	case config.StartFinalized:
		start.Mode = syncer.StartFinalized
	}

	sy := syncer.New(syncer.Deps{
		Source:  src,
		Store:   postgres.NewChainStore(db.Pool),
		Log:     log,
		Metrics: m,
	}, syncer.Config{
		Start:          start,
		BatchSize:      cfg.Sync.BatchSize,
		FollowDistance: cfg.Sync.FollowDistance,
		MaxReorgDepth:  cfg.Sync.MaxReorgDepth,
		ChainID:        cfg.Chain.ID,
		FilterHash:     filter.Fingerprint(),
	})
	if err := sy.Prepare(ctx); err != nil {
		return fmt.Errorf("RunIndexer prepare: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler(reg))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mSrv := httpserver.New(mux, cfg.Metrics.Addr)
	go func() {
		if err := mSrv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics server failed", slog.String("err", err.Error()))
		}
	}()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mSrv.Shutdown(shutdown)
	}()

	w := worker.NewIndexer(worker.IndexerDeps{
		Syncer:   sy,
		Lock:     lock,
		Observer: m,
		Log:      log,
	}, cfg.Sync.PollInterval, cfg.RPC.RetryBase, cfg.RPC.RetryMax)

	log.Info("indexer started", slog.String("schema", cfg.PG.Schema), slog.String("start", cfg.Sync.Start))
	err = w.Run(ctx)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		log.Info("indexer stopped")
		return nil
	case errors.Is(err, syncer.ErrHalted):
		log.Error("indexer halted, operator action required")
		return err
	default:
		return fmt.Errorf("RunIndexer: %w", err)
	}
}

// newSource создаёт источник и сверяет, что сеть поддерживает заявленный уровень
// верификации: пробный блок у головы проверяется целиком. Если уровень не
// поддерживается, при VERIFY_STRICT=false он понижается с предупреждением
func newSource(ctx context.Context, log *slog.Logger, client *rpc.Client, level entity.VerificationLevel,
	filter entity.LogFilter, cfg *config.Config) (*source.Source, entity.VerificationLevel, error) {
	for {
		src, err := source.New(source.Deps{
			Client:            client,
			Level:             level,
			Filter:            filter,
			ConfirmationDepth: cfg.Sync.ConfirmationDepth,
		})
		if err != nil {
			return nil, 0, fmt.Errorf("newSource: %w", err)
		}
		err = selfCheck(ctx, src)
		if err == nil {
			return src, level, nil
		}
		var ve *entity.VerificationError
		if !errors.As(err, &ve) {
			// сеть недоступна или источник неконсистентен - это не вопрос уровня
			return nil, 0, fmt.Errorf("newSource self-check: %w", err)
		}
		if cfg.Verify.Strict || level == entity.VerifyNone {
			return nil, 0, fmt.Errorf("newSource: level %s not supported by network: %w", level, err)
		}
		log.Warn("verification level lowered", slog.String("from", level.String()),
			slog.String("to", (level-1).String()), slog.String("reason", err.Error()))
		level--
	}
}

// selfCheck проверяет один свежий блок на заданном уровне
func selfCheck(ctx context.Context, src *source.Source) error {
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	heads, err := src.Heads(checkCtx)
	if err != nil {
		return err
	}
	if _, err := src.Blocks(checkCtx, heads.Latest.Number, heads.Latest.Number); err != nil {
		return err
	}
	return nil
}
