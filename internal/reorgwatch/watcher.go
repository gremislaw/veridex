package reorgwatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// ProviderSpec - один провайдер из конфигурации. Имя - метка в БД, URL в БД и
// логи не попадает (в нём бывают ключи API)
type ProviderSpec struct {
	Chain, Name, URL string
}

// ParseProviderSpec разбирает "сеть:имя=url"
func ParseProviderSpec(s string) (ProviderSpec, error) {
	head, u, ok := strings.Cut(s, "=")
	if !ok || u == "" {
		return ProviderSpec{}, errors.New("ожидается сеть:имя=url")
	}
	chain, name, ok := strings.Cut(head, ":")
	if !ok || chain == "" || name == "" {
		return ProviderSpec{}, errors.New("ожидается сеть:имя=url")
	}
	return ProviderSpec{Chain: chain, Name: name, URL: u}, nil
}

// ParseProviderSpecs разбирает список и проверяет уникальность пар (сеть, имя)
func ParseProviderSpecs(items []string) ([]ProviderSpec, error) {
	seen := map[[2]string]bool{}
	var out []ProviderSpec
	for _, it := range items {
		sp, err := ParseProviderSpec(it)
		if err != nil {
			// сам элемент не печатаем: в нём URL с ключом
			return nil, fmt.Errorf("REORGWATCH_PROVIDERS: %w", err)
		}
		k := [2]string{sp.Chain, sp.Name}
		if seen[k] {
			return nil, fmt.Errorf("REORGWATCH_PROVIDERS: повтор %s:%s", sp.Chain, sp.Name)
		}
		seen[k] = true
		out = append(out, sp)
	}
	return out, nil
}

// ParseChainPolls разбирает список "сеть:длительность" (например, polygon:1500ms,bsc:1s)
func ParseChainPolls(items []string) (map[string]time.Duration, error) {
	out := make(map[string]time.Duration, len(items))
	for _, it := range items {
		chain, raw, ok := strings.Cut(it, ":")
		if !ok || chain == "" || raw == "" {
			return nil, fmt.Errorf("REORGWATCH_CHAIN_POLLS: %q (ожидается сеть:длительность)", it)
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("REORGWATCH_CHAIN_POLLS: неверная длительность %q для %s", raw, chain)
		}
		out[chain] = d
	}
	return out, nil
}

// WatcherConfig - параметры наблюдателя одного провайдера
type WatcherConfig struct {
	PollInterval  time.Duration
	Timeout       time.Duration
	MaxGap        time.Duration
	Window        int
	SeedDepth     int
	Heartbeat     time.Duration
	MaxBackfill   int
	SkipUnchanged bool
}

// Watcher опрашивает одного провайдера одной сети. Провайдеры независимы:
// у каждого своя известная цепочка и свои интервалы
type Watcher struct {
	chain, name string
	prov        Provider
	store       Store
	log         *slog.Logger
	cfg         WatcherConfig
	now         func() time.Time

	known      []Block // nil - интервал не открыт
	intervalID int64
	lastOK     time.Time
	lastBeat   time.Time
	lastNumber uint64

	wroteAny              bool
	lastLatest, lastFinal string
}

func NewWatcher(sp ProviderSpec, prov Provider, store Store, log *slog.Logger, cfg WatcherConfig) *Watcher {
	if cfg.MaxBackfill <= 0 {
		cfg.MaxBackfill = cfg.Window
	}
	return &Watcher{
		chain: sp.Chain, name: sp.Name, prov: prov, store: store, cfg: cfg, now: time.Now,
		log: log.With(slog.String("chain", sp.Chain), slog.String("provider", sp.Name)),
	}
}

// Run опрашивает провайдера до отмены контекста. Ошибки тика не прерывают цикл
func (w *Watcher) Run(ctx context.Context) {
	defer w.closeInterval()
	t := time.NewTicker(w.cfg.PollInterval)
	defer t.Stop()
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick - один опрос. Недоступность провайдера реорганизацией не считается: тик
// пропускается, а при молчании дольше MaxGap интервал закрывается (разрыв не
// входит в знаменатель N)
func (w *Watcher) Tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := w.now().UTC().Truncate(time.Microsecond)
	hctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()

	head, err := w.prov.Head(hctx)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("reorgwatch: provider unavailable", slog.String("err", err.Error()))
		}
		if w.known != nil && now.Sub(w.lastOK) > w.cfg.MaxGap {
			w.closeInterval()
		}
		return
	}
	if w.known != nil && now.Sub(w.lastOK) > w.cfg.MaxGap {
		w.closeInterval()
	}

	w.record(hctx, now, head)

	fetch := func(hash string) (Block, error) { return w.prov.BlockByHash(hctx, hash) }

	if w.known == nil {
		seed, err := Seed(head.Latest, fetch, w.cfg.SeedDepth)
		if err != nil {
			w.log.Warn("reorgwatch: seed failed", slog.String("err", err.Error()))
			return
		}
		id, err := w.store.OpenInterval(ctx, Interval{
			Chain: w.chain, Provider: w.name, StartedAt: now, StartNumber: head.Latest.Number,
		})
		if err != nil {
			w.log.Error("reorgwatch: open interval failed", slog.String("err", err.Error()))
			return
		}
		w.known, w.intervalID, w.lastBeat, w.lastOK = seed, id, now, now
		w.lastNumber = head.Latest.Number
		return
	}

	res, err := Resolve(w.known, head.Latest, fetch, w.cfg.Window, w.cfg.MaxBackfill)
	switch {
	case errors.Is(err, ErrBackfillLimit):
		w.log.Error("reorgwatch: backfill limit, interval restarted", slog.Uint64("head", head.Latest.Number))
		w.closeInterval()
		return
	case err != nil:
		// сбой подтягивания предков - как недоступность: повторим на следующем тике
		w.log.Warn("reorgwatch: resolve failed", slog.String("err", err.Error()))
		return
	case res.Kind == KindUnresolved:
		w.log.Error("reorgwatch: reorg deeper than window, interval restarted", slog.Uint64("head", head.Latest.Number))
		w.closeInterval()
		return
	}

	if res.Kind == KindReorg {
		ev := ReorgEvent{Chain: w.chain, Provider: w.name, ObservedAt: now, Reorg: *res.Reorg}
		if head.Finalized != nil {
			n := head.Finalized.Number
			ev.FinalizedNumber = &n
		}
		if err := w.store.AddReorg(ctx, ev); err != nil {
			// цепочку не обновляем: событие будет обнаружено повторно
			w.log.Error("reorgwatch: save reorg failed", slog.String("err", err.Error()))
			return
		}
		w.log.Info("reorgwatch: reorg", slog.Uint64("depth", res.Reorg.Depth),
			slog.Uint64("old", res.Reorg.OldHead.Number), slog.Uint64("lca", res.Reorg.LCA.Number))
	}

	w.known, w.lastOK = res.Chain, now
	if head.Latest.Number > w.lastNumber {
		w.lastNumber = head.Latest.Number
	}
	if now.Sub(w.lastBeat) >= w.cfg.Heartbeat {
		w.touch(ctx, now)
	}
}

func (w *Watcher) record(ctx context.Context, now time.Time, head Head) {
	fin := ""
	if head.Finalized != nil {
		fin = head.Finalized.Hash
	}
	if w.cfg.SkipUnchanged && w.wroteAny && w.lastLatest == head.Latest.Hash && w.lastFinal == fin {
		return
	}
	err := w.store.AddObservation(ctx, Observation{
		Chain: w.chain, Provider: w.name, ObservedAt: now, Latest: head.Latest, Finalized: head.Finalized,
	})
	if err != nil {
		w.log.Error("reorgwatch: save observation failed", slog.String("err", err.Error()))
		return
	}
	w.wroteAny, w.lastLatest, w.lastFinal = true, head.Latest.Hash, fin
}

func (w *Watcher) touch(ctx context.Context, at time.Time) {
	if err := w.store.TouchInterval(ctx, w.intervalID, at, w.lastNumber); err != nil {
		w.log.Warn("reorgwatch: heartbeat failed", slog.String("err", err.Error()))
		return
	}
	w.lastBeat = at
}

// closeInterval фиксирует конец интервала по последнему успешному опросу и
// сбрасывает известную цепочку: следующий успешный тик откроет новый интервал
func (w *Watcher) closeInterval() {
	if w.known == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.touch(ctx, w.lastOK)
	w.known = nil
}

// Service запускает наблюдателей всех провайдеров
type Service struct {
	Watchers []*Watcher
}

// Run блокируется до отмены контекста
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, w := range s.Watchers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Run(ctx)
		}()
	}
	wg.Wait()
}
