package chainsim

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gremislaw/veridex/internal/adapter/rpc"
	"github.com/gremislaw/veridex/internal/adapter/source"
	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/verify"
)

func TestSim_Deterministic(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Seed = 0
	cfg.InitialBlocks = 8

	s1, err := New(cfg)
	require.NoError(t, err)
	s2, err := New(cfg)
	require.NoError(t, err)

	for i := uint64(0); i <= cfg.InitialBlocks; i++ {
		require.Equal(t, s1.Block(i).Hash, s2.Block(i).Hash, "block %d hash mismatch", i)
	}
}

func TestSim_VerifyBlocks(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InitialBlocks = 10
	s, err := New(cfg)
	require.NoError(t, err)

	for i := uint64(0); i <= s.Head(); i++ {
		b := s.Block(i)
		require.NoError(t, verify.Block(entity.VerifyFull, b.Header, b.Hash, b.Txs, b.Receipts))
		if i > 0 {
			require.NoError(t, verify.Link(s.Block(i-1).Header, b.Header))
		}
	}
}

func TestSim_ReorgAndFinality(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InitialBlocks = 20
	cfg.FinalityDepth = 10
	cfg.SafeDepth = 4
	s, err := New(cfg)
	require.NoError(t, err)

	require.Equal(t, uint64(10), s.Finalized())
	old18 := s.Block(18).Hash

	// Откат на глубину 3 (до 17) и новая ветка длиной 4 (до 21)
	require.NoError(t, s.Reorg(3, 4))
	require.Equal(t, uint64(21), s.Head())
	require.NotEqual(t, old18, s.Block(18).Hash)
	// Старый блок остался доступен по хешу
	require.NotNil(t, s.BlockByHash(old18))
	// Финальность не отступила
	require.GreaterOrEqual(t, s.Finalized(), uint64(10))

	// Откат глубже finalized запрещён
	err = s.Reorg(s.Head()-s.Finalized()+1, 1)
	require.ErrorIs(t, err, ErrBelowFinalized)
}

func newTestSource(t *testing.T, s *Sim, level entity.VerificationLevel, confDepth uint64) *source.Source {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	cli, err := rpc.New(rpc.Config{
		URL:        srv.URL,
		Timeout:    2 * time.Second,
		MaxRetries: 2,
		RetryBase:  5 * time.Millisecond,
		RetryMax:   20 * time.Millisecond,
	})
	require.NoError(t, err)

	src, err := source.New(source.Deps{
		Client:            cli,
		Level:             level,
		ConfirmationDepth: confDepth,
	})
	require.NoError(t, err)
	return src
}

func TestSim_HTTPSource_EndToEnd(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultConfig()
	cfg.InitialBlocks = 12
	cfg.FinalityDepth = 6
	cfg.SafeDepth = 3
	s, err := New(cfg)
	require.NoError(t, err)

	src := newTestSource(t, s, entity.VerifyFull, 0)

	cid, err := src.ChainID(ctx)
	require.NoError(t, err)
	require.Equal(t, cfg.ChainID, cid)

	heads, err := src.Heads(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(12), heads.Latest.Number)
	require.NotNil(t, heads.Finalized)
	require.Equal(t, uint64(6), heads.Finalized.Number)

	bs, err := src.Blocks(ctx, 1, 6)
	require.NoError(t, err)
	require.Len(t, bs, 6)
}

func TestSim_Tamper_CaughtBySource(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		mode  TamperMode
		level entity.VerificationLevel
		check string
	}{
		{"header", TamperHeader, entity.VerifyHeader, "header_hash"},
		{"log_data", TamperLogData, entity.VerifyReceipts, "receipts_root"},
		{"hide_log", TamperHideLog, entity.VerifyReceipts, "receipts_root"},
		{"reorder", TamperReorder, entity.VerifyReceipts, "receipts_root"},
		{"tx_hash", TamperTxHash, entity.VerifyFull, "receipt_tx_hash"},
		{"tx", TamperTx, entity.VerifyFull, "tx_root"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.InitialBlocks = 6
			cfg.FinalityDepth = 4
			cfg.SafeDepth = 2
			s, err := New(cfg)
			require.NoError(t, err)
			s.SetTamper(tc.mode, 3)

			src := newTestSource(t, s, tc.level, 0)
			_, err = src.Blocks(ctx, 1, 4)
			var ve *entity.VerificationError
			require.ErrorAs(t, err, &ve)
			require.Equal(t, tc.check, ve.Check)
		})
	}
}

func TestSim_TamperParent_Inconsistent(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultConfig()
	cfg.InitialBlocks = 6
	cfg.FinalityDepth = 4
	cfg.SafeDepth = 2
	s, err := New(cfg)
	require.NoError(t, err)
	s.SetTamper(TamperParent, 3)

	src := newTestSource(t, s, entity.VerifyHeader, 0)
	hs, err := src.Headers(ctx, 2, 4)
	require.NoError(t, err)
	require.Len(t, hs, 3)
	// Блок 3 получил чужой parentHash
	require.NotEqual(t, hs[0].Hash, hs[1].ParentHash)
}

func TestSim_LagAndNoFinalityAndFault(t *testing.T) {
	ctx := context.Background()

	// Отстающая реплика: голова прыгает назад
	cfg := DefaultConfig()
	cfg.InitialBlocks = 10
	cfg.FinalityDepth = 6
	cfg.SafeDepth = 3
	s, err := New(cfg)
	require.NoError(t, err)
	src := newTestSource(t, s, entity.VerifyHeader, 0)

	s.Lag(4)
	heads, err := src.Heads(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(6), heads.Latest.Number)
	s.Lag(0)

	// Сбой 429 дважды, затем успех через ретраи клиента
	s.SetFault(Fault{Status: http.StatusTooManyRequests, Count: 2})
	heads, err = src.Heads(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(10), heads.Latest.Number)

	// Режим без тегов safe/finalized (C13)
	cfgNoFin := DefaultConfig()
	cfgNoFin.InitialBlocks = 10
	cfgNoFin.NoFinality = true
	sNoFin, err := New(cfgNoFin)
	require.NoError(t, err)
	srcNoFin := newTestSource(t, sNoFin, entity.VerifyHeader, 4)
	heads, err = srcNoFin.Heads(ctx)
	require.NoError(t, err)
	require.NotNil(t, heads.Finalized)
	require.Equal(t, uint64(6), heads.Finalized.Number)
}
