package syncer_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo/memory"
	"github.com/dekhovalyg/veridex/internal/usecase/syncer"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func defaultCfg() syncer.Config {
	return syncer.Config{
		Start:         syncer.Start{Mode: syncer.StartAt, Number: 0},
		BatchSize:     7,
		MaxReorgDepth: 64,
		ChainID:       1337,
		FilterHash:    "f",
	}
}

func newSyncer(t *testing.T, chain *fakeChain, cfg syncer.Config) (*syncer.Syncer, *memory.Store) {
	t.Helper()
	store := memory.New()
	sy := syncer.New(syncer.Deps{Source: chain, Store: store, Log: discard}, cfg)
	require.NoError(t, sy.Prepare(context.Background()))
	return sy, store
}

// syncToHead шагает, пока шаг не закончится без записи и без отката
func syncToHead(t *testing.T, sy *syncer.Syncer) (reorgs []entity.Reorg) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		res, err := sy.Step(context.Background())
		if errors.Is(err, entity.ErrSourceInconsistent) {
			continue
		}
		require.NoError(t, err)
		if res.Reorg != nil {
			reorgs = append(reorgs, *res.Reorg)
		}
		if res.CaughtUp && res.Appended == 0 && res.Reorg == nil {
			return reorgs
		}
	}
	t.Fatal("синхронизация не сошлась за 1000 шагов")
	return nil
}

// assertMirror - хранилище совпадает с канонической веткой от якоря до головы (I5),
// а отметки финальности не расходятся с сетью (I2)
func assertMirror(t *testing.T, chain *fakeChain, store *memory.Store) {
	t.Helper()
	blocks := store.Blocks()
	require.NotEmpty(t, blocks)
	require.Equal(t, chain.head(), blocks[len(blocks)-1].Number, "tip должен быть на голове")
	for i, b := range blocks {
		want := chain.block(b.Number)
		require.Equal(t, want.Hash, b.Hash, "блок %d не канонический", b.Number)
		require.Equal(t, len(want.Logs), len(b.Logs), "логи блока %d", b.Number)
		if i > 0 {
			require.Equal(t, blocks[i-1].Hash, b.ParentHash, "I1 на высоте %d", b.Number)
		}
		if b.Finality == entity.FinalityFinalized {
			require.LessOrEqual(t, b.Number, chain.cur.fin, "I2: блок %d помечен finalized раньше сети", b.Number)
		}
	}
	st, err := store.State(context.Background())
	require.NoError(t, err)
	if st.Finalized != nil {
		require.Equal(t, chain.block(st.Finalized.Number).Hash, st.Finalized.Hash)
	}
}

func TestFollowsChainFromAnchor(t *testing.T) {
	chain := newFakeChain(50, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())

	assert.Empty(t, syncToHead(t, sy))
	assertMirror(t, chain, store)

	st, _ := store.State(context.Background())
	assert.Equal(t, uint64(0), *st.Anchor)
	require.NotNil(t, st.Finalized)
	assert.Equal(t, chain.cur.fin, st.Finalized.Number)
	assert.Equal(t, chain.cur.safe, st.Safe.Number)

	chain.extend(10)
	assert.Empty(t, syncToHead(t, sy))
	assertMirror(t, chain, store)
}

func TestStartModes(t *testing.T) {
	tests := []struct {
		name  string
		start syncer.Start
		want  uint64
	}{
		{"at", syncer.Start{Mode: syncer.StartAt, Number: 20}, 20},
		{"latest-offset", syncer.Start{Mode: syncer.StartLatest, Offset: 5}, 44},
		{"finalized", syncer.Start{Mode: syncer.StartFinalized}, 49 - 16},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chain := newFakeChain(50, 4, 16)
			cfg := defaultCfg()
			cfg.Start = tt.start
			sy, store := newSyncer(t, chain, cfg)
			syncToHead(t, sy)
			st, _ := store.State(context.Background())
			assert.Equal(t, tt.want, *st.Anchor)
			assertMirror(t, chain, store)
		})
	}
}

// C1: реорганизация ниже финальности - откат до общего предка и догрузка ветки
func TestReorgRollsBackToAncestor(t *testing.T) {
	chain := newFakeChain(40, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())
	syncToHead(t, sy)

	oldTip := chain.block(chain.head())
	orphaned := []entity.Block{chain.block(37), chain.block(38), chain.block(39)}
	chain.reorg(3, 5)

	reorgs := syncToHead(t, sy)
	require.Len(t, reorgs, 1)
	r := reorgs[0]
	assert.Equal(t, uint64(3), r.Depth)
	assert.Equal(t, uint64(36), r.Ancestor.Number)
	assert.Equal(t, oldTip.Ref(), r.OldTip)
	assert.Equal(t, chain.block(37).Ref(), r.NewTip)
	for i, b := range orphaned {
		assert.Equal(t, b.Hash, r.Orphaned[i])
	}
	assertMirror(t, chain, store)
}

// реорганизация на ту же высоту: новых блоков нет, но tip подменён
func TestSameHeightReorg(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())
	syncToHead(t, sy)

	chain.reorg(1, 1)
	reorgs := syncToHead(t, sy)
	require.Len(t, reorgs, 1)
	assert.Equal(t, uint64(1), reorgs[0].Depth)
	assertMirror(t, chain, store)
}

// C2: цепочка ушла на более короткую ветку. Пока её голова ниже tip, доказательства
// нет и данные не трогаются; когда ветка дорастает, откат происходит
func TestShorterChainReorgWaitsForEvidence(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())
	syncToHead(t, sy)
	tipBefore := chain.head()

	chain.reorg(4, 1) // голова теперь на 3 ниже нашего tip
	for i := 0; i < 5; i++ {
		res, err := sy.Step(context.Background())
		require.NoError(t, err)
		assert.Nil(t, res.Reorg)
		assert.True(t, res.CaughtUp)
	}
	st, _ := store.State(context.Background())
	assert.Equal(t, tipBefore, st.Tip.Number, "без доказательства откатываться нельзя")

	chain.extend(3)
	reorgs := syncToHead(t, sy)
	require.Len(t, reorgs, 1)
	assert.Equal(t, uint64(4), reorgs[0].Depth)
	assertMirror(t, chain, store)
}

// C3: отстающая нода объявляет старую финальность - шаг пропускается
func TestStaleHeadsIgnored(t *testing.T) {
	chain := newFakeChain(40, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())
	syncToHead(t, sy)
	before := store.Blocks()

	chain.lagProb = 1
	chain.history = []view{{canon: chain.cur.canon[:20], safe: 10, fin: 5}}
	_, err := sy.Step(context.Background())
	assert.ErrorIs(t, err, entity.ErrSourceInconsistent)
	assert.Equal(t, before, store.Blocks())
}

// C4: при поиске предка ответила реплика со старой веткой. Одиночное наблюдение
// «предка нет» не должно ни останавливать индексатор, ни ничего удалять
func TestInconsistentViewIsNotEnoughToHalt(t *testing.T) {
	chain := newFakeChain(40, 2, 8)
	cfg := defaultCfg()
	cfg.SuspectThreshold = 3
	sy, store := newSyncer(t, chain, cfg)
	syncToHead(t, sy)

	// сеть сделала допустимую реорганизацию, а часть ответов идёт из прошлого
	chain.reorg(5, 6)
	chain.lagProb = 0.5
	for i := 0; i < 200; i++ {
		_, err := sy.Step(context.Background())
		if err != nil {
			require.ErrorIs(t, err, entity.ErrSourceInconsistent)
		}
		st, _ := store.State(context.Background())
		require.Empty(t, st.HaltedReason, "шаг %d", i)
	}
	chain.lagProb = 0
	syncToHead(t, sy)
	assertMirror(t, chain, store)
}

// C5: сеть переписала финализированный блок. После K подтверждений - Halted,
// финализированные данные не удалены, повторный Prepare сообщает о остановке
func TestFinalityViolationHalts(t *testing.T) {
	chain := newFakeChain(40, 2, 8)
	cfg := defaultCfg()
	cfg.SuspectThreshold = 2
	sy, store := newSyncer(t, chain, cfg)
	syncToHead(t, sy)
	st, _ := store.State(context.Background())
	finalized := *st.Finalized

	chain.forceReorg(chain.head()-finalized.Number+2, 20)

	var halted error
	for i := 0; i < 20 && halted == nil; i++ {
		_, err := sy.Step(context.Background())
		if errors.Is(err, syncer.ErrHalted) {
			halted = err
		}
	}
	require.Error(t, halted, "индексатор должен остановиться")

	st, _ = store.State(context.Background())
	assert.NotEmpty(t, st.HaltedReason)
	b, err := store.Block(context.Background(), finalized.Number)
	require.NoError(t, err)
	assert.Equal(t, finalized.Hash, b.Hash, "финализированный блок на месте")

	_, err = sy.Step(context.Background())
	assert.ErrorIs(t, err, syncer.ErrHalted)
	sy2 := syncer.New(syncer.Deps{Source: chain, Store: store, Log: discard}, cfg)
	assert.ErrorIs(t, sy2.Prepare(context.Background()), syncer.ErrHalted)
}

// C6: реорганизация задела незафинализированный стартовый блок - переякорение
func TestReanchorWhenAnchorOrphaned(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	cfg := defaultCfg()
	cfg.Start = syncer.Start{Mode: syncer.StartLatest, Offset: 2}
	cfg.SuspectThreshold = 2
	sy, store := newSyncer(t, chain, cfg)
	syncToHead(t, sy)
	st, _ := store.State(context.Background())
	anchor := *st.Anchor

	chain.reorg(chain.head()-anchor+1, 6)
	reorgs := syncToHead(t, sy)
	require.NotEmpty(t, reorgs)
	st, _ = store.State(context.Background())
	assert.Equal(t, anchor, *st.Anchor, "якорь на той же высоте")
	assertMirror(t, chain, store)
}

// C10: источник из другой сети
func TestChainIDMismatch(t *testing.T) {
	chain := newFakeChain(5, 1, 2)
	cfg := defaultCfg()
	cfg.ChainID = 1
	sy := syncer.New(syncer.Deps{Source: chain, Store: memory.New(), Log: discard}, cfg)
	assert.ErrorIs(t, sy.Prepare(context.Background()), entity.ErrChainIDMismatch)
}

// C12: сетевые ошибки не меняют данные, шаг повторяется
func TestNetworkErrorsAreRetryable(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	sy, store := newSyncer(t, chain, defaultCfg())
	for i := 0; i < 10; i++ {
		chain.errNext = 1
		_, err := sy.Step(context.Background())
		assert.ErrorIs(t, err, errNetwork)
		_, _ = sy.Step(context.Background())
	}
	syncToHead(t, sy)
	assertMirror(t, chain, store)
}

// C13: сеть без тегов финальности - блоки остаются unsafe, синхронизация работает
func TestNoFinalityTags(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	chain.noTags = true
	sy, store := newSyncer(t, chain, defaultCfg())
	syncToHead(t, sy)
	chain.reorg(3, 4)
	syncToHead(t, sy)
	assertMirror(t, chain, store)
	st, _ := store.State(context.Background())
	assert.Nil(t, st.Finalized)
}

func TestFollowDistance(t *testing.T) {
	chain := newFakeChain(30, 4, 16)
	cfg := defaultCfg()
	cfg.FollowDistance = 5
	sy, store := newSyncer(t, chain, cfg)
	syncToHead(t, sy)
	st, _ := store.State(context.Background())
	assert.Equal(t, chain.head()-5, st.Tip.Number)
}
