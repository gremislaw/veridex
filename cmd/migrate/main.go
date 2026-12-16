package main

import (
	"flag"
	"log/slog"
	"os"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/app"
)

func main() {
	set := flag.String("set", app.MigrationSetChain, "набор миграций: chain или reorgwatch")
	flag.Parse()

	cfg := config.New()

	if err := cfg.ValidateSchema(); err != nil {
		slog.Error("bad config", slog.String("err", err.Error()))
		os.Exit(1)
	}

	if err := app.RunMigrate(cfg, *set); err != nil {
		slog.Error("migrate failed", slog.String("err", err.Error()))
		os.Exit(1)
	}
}
