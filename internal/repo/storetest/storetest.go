package storetest

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo"
)

const (
	chainID    = 1337
	filterHash = "f1"
)

// Factory возвращает новое пустое хранилище для каждого подтеста
type Factory func(t *testing.T) repo.ChainStore

// Run - контракт ChainStore. Проверяет не только успешные сценарии, но и
// атомарность: после ошибки состояние хранилища не меняется
func Run(t *testing.T, newStore Factory) {
	tests := []struct {
		name string
		fn   func(t *testing.T, s repo.ChainStore)
	}{
		{"InitRequired", testInitRequired},
		{"InitMismatch", testInitMismatch},
		{"AppendAnchorsFirstBlock", testAppendAnchors},
		{"AppendRoundTrip", testAppendRoundTrip},
		{"AppendRequiresTipLink", testAppendRequiresTipLink},
		{"AppendRequiresInnerLink", testAppendRequiresInnerLink},
		{"AppendRejectsInvalidLogs", testAppendRejectsInvalidLogs},
		{"AppendIgnoresInputFinality", testAppendIgnoresInputFinality},
		{"RollbackRemovesSuffix", testRollbackRemovesSuffix},
		{"RollbackChecksTipAndAncestor", testRollbackChecks},
		{"RollbackBelowAnchorClears", testRollbackBelowAnchor},
		{"RollbackProtectsFinalized", testRollbackProtectsFinalized},
		{"RollbackMovesSafe", testRollbackMovesSafe},
		{"MarkFinality", testMarkFinality},
		{"HeadsAndHalt", testHeadsAndHalt},
		{"ReorgJournalOrder", testReorgJournalOrder},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn(t, newStore(t))
		})
	}
}

func initStore(t *testing.T, s repo.ChainStore) {
	t.Helper()
	require.NoError(t, s.Init(context.Background(), chainID, filterHash))
}

func appendChain(t *testing.T, s repo.ChainStore, start uint64, n int) []entity.Block {
	t.Helper()
	blocks := Chain(start, n, common.Hash{0xaa}, 0)
	require.NoError(t, s.Append(context.Background(), blocks))
	return blocks
}

func tipOf(t *testing.T, s repo.ChainStore) *entity.BlockRef {
	t.Helper()
	st, err := s.State(context.Background())
	require.NoError(t, err)
	return st.Tip
}

func testInitRequired(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	_, err := s.State(ctx)
	assert.ErrorIs(t, err, repo.ErrNotFound)
	assert.ErrorIs(t, s.Append(ctx, Chain(1, 1, common.Hash{}, 0)), repo.ErrNotFound)

	initStore(t, s)
	st, err := s.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, uint64(chainID), st.ChainID)
	assert.Equal(t, filterHash, st.FilterHash)
	assert.Nil(t, st.Tip)
	assert.Nil(t, st.Anchor)
	assert.Nil(t, st.Safe)
	assert.Nil(t, st.Finalized)
}

func testInitMismatch(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	require.NoError(t, s.Init(ctx, chainID, filterHash), "повторный Init с теми же параметрами")
	assert.ErrorIs(t, s.Init(ctx, chainID+1, filterHash), repo.ErrConfigMismatch)
	assert.ErrorIs(t, s.Init(ctx, chainID, "other"), repo.ErrConfigMismatch)
}

func testAppendAnchors(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	require.NoError(t, s.Append(ctx, nil), "пустой батч - no-op")
	blocks := appendChain(t, s, 100, 5)

	st, err := s.State(ctx)
	require.NoError(t, err)
	require.NotNil(t, st.Anchor)
	assert.Equal(t, uint64(100), *st.Anchor)
	assert.Equal(t, blocks[4].Ref(), *st.Tip)

	h, err := s.HeaderAt(ctx, 102)
	require.NoError(t, err)
	assert.Equal(t, blocks[2].Header, h)
	_, err = s.HeaderAt(ctx, 99)
	assert.ErrorIs(t, err, repo.ErrNotFound)
	_, err = s.HeaderAt(ctx, 105)
	assert.ErrorIs(t, err, repo.ErrNotFound)

	hs, err := s.Headers(ctx, 98, 106)
	require.NoError(t, err)
	require.Len(t, hs, 5)
	for i, h := range hs {
		assert.Equal(t, blocks[i].Header, h)
	}
}

func testAppendRoundTrip(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := Chain(10, 30, common.Hash{0x01}, 0)
	require.NoError(t, s.Append(ctx, blocks[:10]))
	require.NoError(t, s.Append(ctx, blocks[10:]))

	for _, want := range blocks {
		got, err := s.Block(ctx, want.Number)
		require.NoError(t, err)
		want.Finality = entity.FinalityUnsafe
		if len(want.Logs) == 0 {
			want.Logs = nil
		}
		if len(got.Logs) == 0 {
			got.Logs = nil
		}
		assert.Equal(t, want, got, "блок %d", want.Number)
	}
}

func testAppendRequiresTipLink(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 3)
	tip := blocks[2]

	wrongParent := Chain(103, 2, common.Hash{0xde, 0xad}, 0)
	assert.ErrorIs(t, s.Append(ctx, wrongParent), repo.ErrTipMismatch)

	gap := Chain(104, 2, tip.Hash, 0)
	assert.ErrorIs(t, s.Append(ctx, gap), repo.ErrTipMismatch)

	overlap := Chain(102, 2, blocks[1].Hash, 7)
	assert.ErrorIs(t, s.Append(ctx, overlap), repo.ErrTipMismatch)

	assert.Equal(t, tip.Ref(), *tipOf(t, s), "после ошибок tip не изменился")
}

func testAppendRequiresInnerLink(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 2)

	next := Chain(102, 4, blocks[1].Hash, 0)
	broken := append([]entity.Block{}, next...)
	broken[2].ParentHash = common.Hash{0x55}
	assert.ErrorIs(t, s.Append(ctx, broken), repo.ErrNotLinked)

	skipped := []entity.Block{next[0], next[2]}
	assert.ErrorIs(t, s.Append(ctx, skipped), repo.ErrNotLinked)

	assert.Equal(t, blocks[1].Ref(), *tipOf(t, s), "батч записан частично")
	_, err := s.HeaderAt(ctx, 102)
	assert.ErrorIs(t, err, repo.ErrNotFound)
}

func testAppendRejectsInvalidLogs(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 1)

	b := NewBlock(101, blocks[0].Hash, 0)
	b.Logs = []entity.Log{logFor(b, 0), logFor(b, 0)}
	assert.ErrorIs(t, s.Append(ctx, []entity.Block{b}), repo.ErrInvalidBlock, "дубль LogIndex")

	b.Logs = []entity.Log{logFor(b, 0)}
	b.Logs[0].BlockHash = common.Hash{0x99}
	assert.ErrorIs(t, s.Append(ctx, []entity.Block{b}), repo.ErrInvalidBlock, "лог чужого блока")

	assert.Equal(t, blocks[0].Ref(), *tipOf(t, s))
}

func testAppendIgnoresInputFinality(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := Chain(1, 2, common.Hash{}, 0)
	blocks[0].Finality = entity.FinalityFinalized
	require.NoError(t, s.Append(ctx, blocks))

	b, err := s.Block(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, entity.FinalityUnsafe, b.Finality)
	st, _ := s.State(ctx)
	assert.Nil(t, st.Finalized)
}

func testRollbackRemovesSuffix(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 10)

	var wantLogs int64
	var wantOrphaned []common.Hash
	for _, b := range blocks[6:] {
		wantLogs += int64(len(b.Logs))
		wantOrphaned = append(wantOrphaned, b.Hash)
	}
	newTip := NewBlock(106, blocks[5].Hash, 1)
	rec, err := s.Rollback(ctx, entity.Reorg{
		OldTip:   blocks[9].Ref(),
		NewTip:   newTip.Ref(),
		Ancestor: blocks[5].Ref(),
	})
	require.NoError(t, err)
	assert.NotZero(t, rec.ID)
	assert.Equal(t, uint64(4), rec.Depth)
	assert.Equal(t, wantOrphaned, rec.Orphaned)
	assert.Equal(t, wantLogs, rec.LogsRemoved)
	assert.False(t, rec.DetectedAt.IsZero())

	assert.Equal(t, blocks[5].Ref(), *tipOf(t, s))
	_, err = s.Block(ctx, 106)
	assert.ErrorIs(t, err, repo.ErrNotFound)

	fork := Chain(106, 6, blocks[5].Hash, 1)
	require.NoError(t, s.Append(ctx, fork), "новая ветка поверх предка")
	assert.Equal(t, fork[5].Ref(), *tipOf(t, s))

	journal, err := s.Reorgs(ctx, 10)
	require.NoError(t, err)
	require.Len(t, journal, 1)
	assert.Equal(t, rec.ID, journal[0].ID)
	assert.Equal(t, newTip.Ref(), journal[0].NewTip)
	assert.Equal(t, wantOrphaned, journal[0].Orphaned)
}

func testRollbackChecks(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 5)
	tip := blocks[4].Ref()

	_, err := s.Rollback(ctx, entity.Reorg{OldTip: blocks[3].Ref(), Ancestor: blocks[1].Ref()})
	assert.ErrorIs(t, err, repo.ErrTipMismatch, "устаревший tip")

	_, err = s.Rollback(ctx, entity.Reorg{OldTip: tip, Ancestor: entity.BlockRef{Number: 102, Hash: common.Hash{1}}})
	assert.ErrorIs(t, err, repo.ErrAncestorMismatch)

	_, err = s.Rollback(ctx, entity.Reorg{OldTip: tip, Ancestor: tip})
	assert.ErrorIs(t, err, repo.ErrTipMismatch, "предок не ниже tip")

	assert.Equal(t, tip, *tipOf(t, s))
	journal, err := s.Reorgs(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, journal, "неудачный откат не пишет журнал")
}

func testRollbackBelowAnchor(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 3)

	rec, err := s.Rollback(ctx, entity.Reorg{
		OldTip:   blocks[2].Ref(),
		Ancestor: entity.BlockRef{Number: 99},
	})
	require.NoError(t, err)
	assert.Len(t, rec.Orphaned, 3)

	st, err := s.State(ctx)
	require.NoError(t, err)
	assert.Nil(t, st.Tip)
	assert.Nil(t, st.Anchor)

	fresh := Chain(100, 2, common.Hash{0x77}, 3)
	require.NoError(t, s.Append(ctx, fresh), "после очистки принимается любой первый блок")
	st, _ = s.State(ctx)
	assert.Equal(t, uint64(100), *st.Anchor)
}

func testRollbackProtectsFinalized(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 6)
	require.NoError(t, s.MarkFinality(ctx, entity.FinalityFinalized, blocks[3].Ref()))

	_, err := s.Rollback(ctx, entity.Reorg{OldTip: blocks[5].Ref(), Ancestor: blocks[2].Ref()})
	assert.ErrorIs(t, err, repo.ErrFinalizedRollback)
	assert.Equal(t, blocks[5].Ref(), *tipOf(t, s), "отказ не должен ничего удалить")

	_, err = s.Rollback(ctx, entity.Reorg{OldTip: blocks[5].Ref(), Ancestor: blocks[3].Ref()})
	require.NoError(t, err, "откат ровно до финализированного блока разрешён")
	st, _ := s.State(ctx)
	assert.Equal(t, blocks[3].Ref(), *st.Finalized)
}

func testRollbackMovesSafe(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 6)
	require.NoError(t, s.MarkFinality(ctx, entity.FinalitySafe, blocks[4].Ref()))

	_, err := s.Rollback(ctx, entity.Reorg{OldTip: blocks[5].Ref(), Ancestor: blocks[2].Ref()})
	require.NoError(t, err, "safe-блоки откатывать можно")
	st, _ := s.State(ctx)
	require.NotNil(t, st.Safe)
	assert.Equal(t, blocks[2].Ref(), *st.Safe, "safe сдвигается на предка")
	b, _ := s.Block(ctx, 102)
	assert.Equal(t, entity.FinalitySafe, b.Finality)
}

func testMarkFinality(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 6)

	require.NoError(t, s.MarkFinality(ctx, entity.FinalitySafe, blocks[3].Ref()))
	require.NoError(t, s.MarkFinality(ctx, entity.FinalityFinalized, blocks[1].Ref()))

	want := []entity.Finality{
		entity.FinalityFinalized, entity.FinalityFinalized,
		entity.FinalitySafe, entity.FinalitySafe,
		entity.FinalityUnsafe, entity.FinalityUnsafe,
	}
	for i, b := range blocks {
		got, err := s.Block(ctx, b.Number)
		require.NoError(t, err)
		assert.Equal(t, want[i], got.Finality, "блок %d", b.Number)
	}
	st, _ := s.State(ctx)
	assert.Equal(t, blocks[3].Ref(), *st.Safe)
	assert.Equal(t, blocks[1].Ref(), *st.Finalized)

	require.NoError(t, s.MarkFinality(ctx, entity.FinalitySafe, blocks[2].Ref()), "понижение - no-op")
	st, _ = s.State(ctx)
	assert.Equal(t, blocks[3].Ref(), *st.Safe)

	require.NoError(t, s.MarkFinality(ctx, entity.FinalityFinalized, blocks[4].Ref()))
	st, _ = s.State(ctx)
	assert.Equal(t, blocks[4].Ref(), *st.Safe, "finalized тянет за собой safe")

	err := s.MarkFinality(ctx, entity.FinalityFinalized, entity.BlockRef{Number: 105, Hash: common.Hash{1}})
	assert.ErrorIs(t, err, repo.ErrFinalityConflict)
	err = s.MarkFinality(ctx, entity.FinalityFinalized, entity.BlockRef{Number: 200})
	assert.ErrorIs(t, err, repo.ErrNotFound)
}

func testHeadsAndHalt(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	heads := entity.HeadNumbers{Latest: 120, Safe: 110, Finalized: 90}
	require.NoError(t, s.SaveHeads(ctx, heads))
	require.NoError(t, s.Halt(ctx, "deep reorg"))

	st, err := s.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, heads, st.SourceHeads)
	assert.Equal(t, "deep reorg", st.HaltedReason)

	require.NoError(t, s.Halt(ctx, ""))
	st, _ = s.State(ctx)
	assert.Empty(t, st.HaltedReason)
}

func testReorgJournalOrder(t *testing.T, s repo.ChainStore) {
	ctx := context.Background()
	initStore(t, s)
	blocks := appendChain(t, s, 100, 4)

	var ids []int64
	parent := blocks[3]
	for i := 0; i < 3; i++ {
		fork := Chain(parent.Number+1, 2, parent.Hash, uint64(i+1))
		require.NoError(t, s.Append(ctx, fork))
		rec, err := s.Rollback(ctx, entity.Reorg{OldTip: fork[1].Ref(), Ancestor: parent.Ref()})
		require.NoError(t, err)
		ids = append(ids, rec.ID)
	}
	journal, err := s.Reorgs(ctx, 2)
	require.NoError(t, err)
	require.Len(t, journal, 2)
	assert.Equal(t, ids[2], journal[0].ID)
	assert.Equal(t, ids[1], journal[1].ID)
}

func logFor(b entity.Block, idx uint) entity.Log {
	return entity.Log{
		BlockNumber: b.Number,
		BlockHash:   b.Hash,
		LogIndex:    idx,
		Address:     common.Address{1},
		Topics:      []common.Hash{{2}},
		Data:        []byte{3},
	}
}
