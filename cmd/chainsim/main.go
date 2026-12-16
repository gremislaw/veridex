// chainsim - эмулятор EVM-сети с JSON-RPC по HTTP и WebSocket
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/gremislaw/veridex/internal/chainsim"
)

func main() {
	if err := run(); err != nil {
		slog.Error("chainsim: run failed", slog.String("err", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	cfg := chainsim.DefaultConfig()
	cfg.Seed = envUint("SIM_SEED", 0)
	cfg.ChainID = envUint("SIM_CHAIN_ID", cfg.ChainID)
	cfg.InitialBlocks = envUint("SIM_BLOCKS", cfg.InitialBlocks)
	cfg.FinalityDepth = envUint("SIM_FINALITY_DEPTH", cfg.FinalityDepth)
	cfg.SafeDepth = envUint("SIM_SAFE_DEPTH", cfg.SafeDepth)
	cfg.NoFinality = os.Getenv("SIM_NO_FINALITY") == "true"

	sim, err := chainsim.New(cfg)
	if err != nil {
		return err
	}

	addr := os.Getenv("SIM_ADDR")
	if addr == "" {
		addr = ":8545"
	}
	srv := &http.Server{Addr: addr, Handler: sim.Handler(), ReadHeaderTimeout: 5 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// автомайнинг; каждые SIM_REORG_EVERY блоков голова откатывается на SIM_REORG_DEPTH
	interval := time.Duration(envUint("SIM_BLOCK_INTERVAL_MS", 2000)) * time.Millisecond
	reorgEvery := envUint("SIM_REORG_EVERY", 0)
	reorgDepth := envUint("SIM_REORG_DEPTH", 2)
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		var mined uint64
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if reorgEvery > 0 && mined > 0 && mined%reorgEvery == 0 {
				if err := sim.Reorg(reorgDepth, reorgDepth+1); err != nil {
					slog.Warn("chainsim: reorg skipped", slog.String("err", err.Error()))
				}
			} else {
				sim.Mine(1)
			}
			mined++
		}
	}()

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	slog.Info("chainsim: listening", slog.String("addr", addr), slog.Uint64("chain_id", cfg.ChainID))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func envUint(key string, def uint64) uint64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		slog.Warn("chainsim: bad env, using default", slog.String("key", key))
		return def
	}
	return n
}
