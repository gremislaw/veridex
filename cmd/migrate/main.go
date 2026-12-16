package main

import (
	"log/slog"
	"os"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/app"
)

func main() {
	cfg := config.New()

	if err := cfg.ValidateSchema(); err != nil {
		slog.Error("bad config", slog.String("err", err.Error()))
		os.Exit(1)
	}

	if err := app.RunMigrate(cfg); err != nil {
		slog.Error("migrate failed", slog.String("err", err.Error()))
		os.Exit(1)
	}
}
