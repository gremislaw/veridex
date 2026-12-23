package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/reorgwatch"
	"github.com/gremislaw/veridex/internal/reorgwatch/analyze"
	"github.com/gremislaw/veridex/pkg/logger"
	"github.com/gremislaw/veridex/pkg/postgres"
)

func main() {
	cfg := config.New()
	if err := cfg.ValidateSchema(); err != nil {
		slog.Error("invalid schema", slog.String("err", err.Error()))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if len(os.Args) > 1 && os.Args[1] == "analyze" {
		if err := runAnalyze(ctx, cfg, os.Args[2:]); err != nil {
			slog.Error("analyze failed", slog.String("err", err.Error()))
			os.Exit(1)
		}
		return
	}

	if err := runWatch(ctx, cfg); err != nil {
		slog.Error("reorgwatch failed", slog.String("err", err.Error()))
		os.Exit(1)
	}
}

func runWatch(ctx context.Context, cfg *config.Config) error {
	specs, err := reorgwatch.ParseProviderSpecs(cfg.Reorgwatch.Providers)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		return fmt.Errorf("REORGWATCH_PROVIDERS is empty")
	}
	chainPolls, err := reorgwatch.ParseChainPolls(cfg.Reorgwatch.ChainPolls)
	if err != nil {
		return err
	}

	log := logger.New(cfg.Log.Level)
	pg, err := postgres.New(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return err
	}
	defer pg.Close()

	store := reorgwatch.NewPGStore(pg.Pool)
	baseCfg := reorgwatch.WatcherConfig{
		PollInterval:  cfg.Reorgwatch.PollInterval,
		Timeout:       cfg.Reorgwatch.Timeout,
		MaxGap:        cfg.Reorgwatch.MaxGap,
		Window:        cfg.Reorgwatch.Window,
		SeedDepth:     cfg.Reorgwatch.SeedDepth,
		Heartbeat:     cfg.Reorgwatch.Heartbeat,
		SkipUnchanged: cfg.Reorgwatch.SkipUnchanged,
	}

	watchers := make([]*reorgwatch.Watcher, 0, len(specs))
	for _, sp := range specs {
		wcfg := baseCfg
		if d, ok := chainPolls[sp.Chain]; ok {
			wcfg.PollInterval = d
		}
		prov := reorgwatch.NewHTTPProvider(sp.URL, cfg.Reorgwatch.Timeout, cfg.Reorgwatch.MaxRetries, cfg.Reorgwatch.RetryBase)
		watchers = append(watchers, reorgwatch.NewWatcher(sp, prov, store, log, wcfg))
	}

	log.Info("reorgwatch started", slog.Int("providers", len(watchers)), slog.String("schema", cfg.PG.Schema))
	(&reorgwatch.Service{Watchers: watchers}).Run(ctx)
	log.Info("reorgwatch stopped")
	return nil
}

func runAnalyze(ctx context.Context, cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	chain := fs.String("chain", "", "фильтр по сети (пусто - все сети)")
	alpha := fs.Float64("alpha", 0.05, "уровень значимости границ")
	minProv := fs.Int("min-providers", 1, "минимум провайдеров для подтверждения")
	epsRaw := fs.String("eps", "1e-3,1e-4,1e-5", "пороги риска через запятую")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var eps []float64
	for _, s := range strings.Split(*epsRaw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 || v >= 1 {
			return fmt.Errorf("invalid epsilon %q", s)
		}
		eps = append(eps, v)
	}

	pg, err := postgres.New(ctx, cfg.DSN(), cfg.PG.Schema)
	if err != nil {
		return err
	}
	defer pg.Close()

	store := reorgwatch.NewPGStore(pg.Pool)
	rawEvents, err := store.ListReorgs(ctx, *chain)
	if err != nil {
		return err
	}
	rawIvs, err := store.ListIntervals(ctx, *chain)
	if err != nil {
		return err
	}

	events := make([]analyze.Event, len(rawEvents))
	for i, e := range rawEvents {
		events[i] = analyze.Event{
			Chain: e.Chain, Provider: e.Provider, LCAHash: e.Reorg.LCA.Hash, Depth: e.Reorg.Depth,
		}
	}
	ivs := make([]analyze.Interval, len(rawIvs))
	for i, iv := range rawIvs {
		ivs[i] = analyze.Interval{
			Chain: iv.Chain, Provider: iv.Provider, Start: iv.StartNumber, Stop: iv.StopNumber,
		}
	}

	params := analyze.Params{Alpha: *alpha, Epsilons: eps, MinProviders: *minProv}
	reps := analyze.Analyze(events, ivs, params)
	analyze.Print(os.Stdout, reps, params)
	return nil
}
