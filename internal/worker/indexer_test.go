package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/usecase/syncer"
)

type scriptedStepper struct {
	steps []func() (syncer.Result, error)
	calls int
}

func (s *scriptedStepper) Step(context.Context) (syncer.Result, error) {
	i := min(s.calls, len(s.steps)-1)
	s.calls++
	return s.steps[i]()
}

func newTestIndexer(st Stepper, wake <-chan struct{}) *Indexer {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewIndexer(IndexerDeps{Syncer: st, Log: log, Wake: wake}, time.Hour, time.Millisecond, 5*time.Millisecond)
}

func TestIndexerStopsOnHalt(t *testing.T) {
	st := &scriptedStepper{steps: []func() (syncer.Result, error){
		func() (syncer.Result, error) { return syncer.Result{Appended: 5}, nil },
		func() (syncer.Result, error) { return syncer.Result{}, entity.ErrSourceInconsistent },
		func() (syncer.Result, error) { return syncer.Result{}, errors.New("network") },
		func() (syncer.Result, error) { return syncer.Result{}, syncer.ErrHalted },
	}}
	err := newTestIndexer(st, nil).Run(context.Background())
	assert.ErrorIs(t, err, syncer.ErrHalted)
	assert.Equal(t, 4, st.calls, "догрузка без паузы, ошибки - с ретраем")
}

func TestIndexerWakesOnNewHeads(t *testing.T) {
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	st := &scriptedStepper{steps: []func() (syncer.Result, error){
		func() (syncer.Result, error) { return syncer.Result{CaughtUp: true}, nil },
		func() (syncer.Result, error) { close(done); return syncer.Result{}, syncer.ErrHalted },
	}}
	go func() { _ = newTestIndexer(st, wake).Run(context.Background()) }()
	time.Sleep(20 * time.Millisecond)
	wake <- struct{}{}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("пробуждение по newHeads не сработало (poll = 1h)")
	}
}

func TestIndexerStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	st := &scriptedStepper{steps: []func() (syncer.Result, error){
		func() (syncer.Result, error) { return syncer.Result{CaughtUp: true}, nil },
	}}
	errCh := make(chan error, 1)
	go func() { errCh <- newTestIndexer(st, nil).Run(ctx) }()
	cancel()
	select {
	case err := <-errCh:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("Run не завершился после отмены")
	}
}

func TestBackoffBounded(t *testing.T) {
	w := newTestIndexer(&scriptedStepper{}, nil)
	for f := 1; f < 100; f++ {
		d := w.backoff(f)
		assert.Positive(t, d)
		assert.LessOrEqual(t, d, w.retryMax)
	}
}
