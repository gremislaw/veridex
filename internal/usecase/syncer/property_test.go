package syncer_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"pgregory.net/rapid"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo/memory"
	"github.com/dekhovalyg/veridex/internal/usecase/syncer"
)

// TestPropertyConvergence - случайные последовательности событий сети и шагов
// синхронизатора. После каждого действия проверяются I1 (связность) и I2
// (финализированное каноническое), в конце, когда сеть успокоилась, - I5
// (хранилище совпадает с канонической веткой от якоря до головы)
func TestPropertyConvergence(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		finDepth := rapid.Uint64Range(3, 12).Draw(rt, "finDepth")
		safeDepth := rapid.Uint64Range(1, finDepth).Draw(rt, "safeDepth")
		chain := newFakeChain(rapid.IntRange(1, 40).Draw(rt, "initial"), safeDepth, finDepth)
		chain.rng = rand.New(rand.NewPCG(rapid.Uint64().Draw(rt, "seed1"), rapid.Uint64().Draw(rt, "seed2")))
		chain.noTags = rapid.Bool().Draw(rt, "noTags")

		cfg := defaultCfg()
		cfg.BatchSize = rapid.IntRange(1, 10).Draw(rt, "batch")
		cfg.SuspectThreshold = 5
		if rapid.Bool().Draw(rt, "startLatest") {
			cfg.Start = syncer.Start{Mode: syncer.StartLatest, Offset: rapid.Uint64Range(0, 5).Draw(rt, "offset")}
		}
		store := memory.New()
		sy := syncer.New(syncer.Deps{Source: chain, Store: store, Log: discard}, cfg)
		if err := sy.Prepare(context.Background()); err != nil {
			rt.Fatal(err)
		}

		step := func(rt *rapid.T) {
			for i := rapid.IntRange(1, 5).Draw(rt, "steps"); i > 0; i-- {
				_, err := sy.Step(context.Background())
				if err != nil && !errors.Is(err, entity.ErrSourceInconsistent) && !errors.Is(err, errNetwork) {
					rt.Fatalf("неожиданная ошибка шага: %v", err)
				}
			}
			checkInvariants(rt, chain, store)
		}

		rt.Repeat(map[string]func(*rapid.T){
			"extend": func(rt *rapid.T) {
				chain.extend(rapid.IntRange(1, 5).Draw(rt, "k"))
			},
			"reorg": func(rt *rapid.T) {
				maxDepth := min(chain.maxReorgDepth(), 10)
				if maxDepth == 0 {
					rt.Skip("нечего откатывать")
				}
				depth := rapid.Uint64Range(1, maxDepth).Draw(rt, "depth")
				chain.reorg(depth, rapid.IntRange(0, int(depth)+3).Draw(rt, "length"))
			},
			"step": step,
			"lag": func(rt *rapid.T) {
				// реплика отстаёт на несколько последних изменений сети
				if len(chain.history) > 3 {
					chain.history = chain.history[len(chain.history)-3:]
				}
				chain.lagProb = rapid.SampledFrom([]float64{0, 0.2, 0.5}).Draw(rt, "lagProb")
			},
			"netErr": func(rt *rapid.T) {
				chain.errNext = rapid.IntRange(1, 3).Draw(rt, "errs")
			},
			"": func(rt *rapid.T) {
				checkInvariants(rt, chain, store)
			},
		})

		// сеть успокоилась и продолжает расти: голова должна перерасти наш tip,
		// иначе реорганизацию на короткую ветку нечем доказать (C2)
		chain.lagProb, chain.errNext = 0, 0
		if blocks := store.Blocks(); len(blocks) > 0 {
			if tip := blocks[len(blocks)-1].Number; tip >= chain.head() {
				chain.extend(int(tip-chain.head()) + 1)
			}
		}
		for i := 0; i < 1000; i++ {
			res, err := sy.Step(context.Background())
			// до порога подтверждений подозрительные наблюдения - ErrSourceInconsistent
			if errors.Is(err, entity.ErrSourceInconsistent) {
				continue
			}
			if err != nil {
				rt.Fatalf("шаг на спокойной сети: %v", err)
			}
			if res.CaughtUp && res.Appended == 0 && res.Reorg == nil {
				break
			}
		}
		checkMirror(rt, chain, store)
	})
}

func checkInvariants(rt *rapid.T, chain *fakeChain, store *memory.Store) {
	st, err := store.State(context.Background())
	if err != nil {
		rt.Fatal(err)
	}
	if st.HaltedReason != "" {
		rt.Fatalf("индексатор остановился без нарушения финальности: %s", st.HaltedReason)
	}
	blocks := store.Blocks()
	for i, b := range blocks {
		if i > 0 && b.ParentHash != blocks[i-1].Hash {
			rt.Fatalf("I1 нарушен на высоте %d", b.Number)
		}
		if b.Finality == entity.FinalityFinalized {
			if b.Number > chain.cur.fin || chain.block(b.Number).Hash != b.Hash {
				rt.Fatalf("I2 нарушен: блок %d помечен finalized, но не финализирован в сети", b.Number)
			}
		}
	}
}

func checkMirror(rt *rapid.T, chain *fakeChain, store *memory.Store) {
	checkInvariants(rt, chain, store)
	blocks := store.Blocks()
	if len(blocks) == 0 {
		rt.Fatal("хранилище пусто после сходимости")
	}
	if tip := blocks[len(blocks)-1].Number; tip != chain.head() {
		rt.Fatalf("I5: tip %d, голова сети %d", tip, chain.head())
	}
	for _, b := range blocks {
		want := chain.block(b.Number)
		if want.Hash != b.Hash || len(want.Logs) != len(b.Logs) {
			rt.Fatalf("I5: блок %d не совпадает с каноническим", b.Number)
		}
	}
}
