package main

import (
	"log/slog"
	"os"

	"github.com/dekhovalyg/veridex/config"
	"github.com/dekhovalyg/veridex/internal/app"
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
