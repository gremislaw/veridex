package worker

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/usecase/syncer"
)

// Stepper - один шаг синхронизации (usecase/syncer.Syncer)
type Stepper interface {
	Step(ctx context.Context) (syncer.Result, error)
}

// StepObserver - метрики шагов (internal/metrics.Indexer)
type StepObserver interface {
	Step(took time.Duration, err error)
}

// LockChecker - проверка, что блокировка единственного писателя ещё наша
type LockChecker interface {
	Check(ctx context.Context) error
}

// Indexer - цикл индексатора. Пока цель не достигнута, шаги идут подряд
// (догрузка истории); когда догнали голову - ждём тика или пробуждения по
// newHeads. Ошибки источника не останавливают цикл, только откладывают шаг
type Indexer struct {
	syncer   Stepper
	lock     LockChecker
	observer StepObserver
	log      *slog.Logger
	poll     time.Duration
	wake     <-chan struct{}

	retryBase, retryMax time.Duration
}

type IndexerDeps struct {
	Syncer   Stepper
	Lock     LockChecker
	Observer StepObserver
	Log      *slog.Logger
	// Wake - необязательный канал пробуждения (подписка newHeads)
	Wake <-chan struct{}
}

func NewIndexer(d IndexerDeps, poll, retryBase, retryMax time.Duration) *Indexer {
	return &Indexer{
		syncer: d.Syncer, lock: d.Lock, observer: d.Observer, log: d.Log, wake: d.Wake,
		poll: poll, retryBase: retryBase, retryMax: retryMax,
	}
}

// Run возвращается при отмене контекста, остановке индексатора (ErrHalted) или
// потере блокировки писателя
func (w *Indexer) Run(ctx context.Context) error {
	failures := 0
	for {
		if w.lock != nil {
			if err := w.lock.Check(ctx); err != nil {
				return err
			}
		}

		started := time.Now()
		res, err := w.syncer.Step(ctx)
		if w.observer != nil {
			w.observer.Step(time.Since(started), err)
		}

		var wait time.Duration
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, syncer.ErrHalted):
			w.log.Error("indexer: halted, operator action required", slog.String("err", err.Error()))
			return err
		case err != nil:
			failures++
			wait = w.backoff(failures)
			level := slog.LevelWarn
			if errors.Is(err, entity.ErrSourceInconsistent) {
				level = slog.LevelInfo
			}
			w.log.Log(ctx, level, "indexer: step failed",
				slog.String("err", err.Error()), slog.Int("failures", failures), slog.Duration("retry_in", wait))
		case !res.CaughtUp:
			failures = 0
			continue
		default:
			failures = 0
			wait = w.poll
		}

		if !w.sleep(ctx, wait) {
			return ctx.Err()
		}
	}
}

// backoff - экспоненциальная задержка с полным джиттером
func (w *Indexer) backoff(failures int) time.Duration {
	d := w.retryBase << min(failures-1, 20)
	if d <= 0 || d > w.retryMax {
		d = w.retryMax
	}
	return time.Duration(rand.Int64N(int64(d)) + 1)
}

// sleep ждёт d, пробуждение или отмену; false - контекст отменён
func (w *Indexer) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-w.wake:
	}
	return true
}
