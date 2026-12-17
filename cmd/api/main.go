package main

import (
	"log/slog"
	"os"

	"github.com/gremislaw/veridex/config"
	"github.com/gremislaw/veridex/internal/app"
)

func main() {
	if err := app.RunAPI(config.New()); err != nil {
		slog.Error("api failed", slog.String("err", err.Error()))
		os.Exit(1)
	}
}
