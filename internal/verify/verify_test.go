package verify

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/entity"
)

// fixture собирает согласованный блок: заголовок с корнями и bloom, квитанции с логами
func fixture(t *testing.T) (*types.Header, types.Transactions, types.Receipts) {
	t.Helper()
	txs := types.Transactions{
		types.NewTx(&types.LegacyTx{Nonce: 0, GasPrice: big.NewInt(1), Gas: 21000, Value: big.NewInt(1)}),
		types.NewTx(&types.LegacyTx{Nonce: 1, GasPrice: big.NewInt(1), Gas: 21000, Value: big.NewInt(2)}),
	}
	h := &types.Header{Number: big.NewInt(10), Difficulty: big.NewInt(0), Time: 100}
	rs := make(types.Receipts, len(txs))
	var idx uint
	for i, tx := range txs {
		rs[i] = &types.Receipt{
			Status: types.ReceiptStatusSuccessful,
			TxHash: tx.Hash(),
			Logs: []*types.Log{{
				Address: common.HexToAddress("0x01"),
				Topics:  []common.Hash{common.HexToHash("0xaa"), common.BigToHash(big.NewInt(int64(i)))},
				Data:    []byte{byte(i)},
				Index:   idx,
			}},
		}
		rs[i].Bloom = types.CreateBloom(rs[i])
		idx++
	}
	h.Bloom = types.CreateBloom(&types.Receipt{Logs: append(append([]*types.Log{}, rs[0].Logs...), rs[1].Logs...)})
	h.ReceiptHash = types.DeriveSha(rs, trie.NewStackTrie(nil))
	h.TxHash = types.DeriveSha(txs, trie.NewStackTrie(nil))
	for _, r := range rs {
		for _, l := range r.Logs {
			l.BlockHash = h.Hash()
		}
	}
	return h, txs, rs
}

func TestBlock_OK(t *testing.T) {
	h, txs, rs := fixture(t)
	require.NoError(t, Block(entity.VerifyFull, h, h.Hash(), txs, rs))
}

func TestBlock_Attacks(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(h *types.Header, txs types.Transactions, rs types.Receipts) (*types.Header, common.Hash)
		level  entity.VerificationLevel
		check  string
	}{
		{"подмена заголовка", func(h *types.Header, _ types.Transactions, _ types.Receipts) (*types.Header, common.Hash) {
			want := h.Hash()
			c := types.CopyHeader(h)
			c.GasUsed++
			return c, want
		}, entity.VerifyHeader, "header_hash"},
		{"подмена data лога", func(h *types.Header, _ types.Transactions, rs types.Receipts) (*types.Header, common.Hash) {
			rs[0].Logs[0].Data = []byte{0xff}
			return h, h.Hash()
		}, entity.VerifyReceipts, "receipts_root"},
		{"сокрытие лога", func(h *types.Header, _ types.Transactions, rs types.Receipts) (*types.Header, common.Hash) {
			rs[1].Logs = nil
			return h, h.Hash()
		}, entity.VerifyReceipts, "receipts_root"},
		{"перестановка квитанций", func(h *types.Header, _ types.Transactions, rs types.Receipts) (*types.Header, common.Hash) {
			rs[0], rs[1] = rs[1], rs[0]
			return h, h.Hash()
		}, entity.VerifyReceipts, "receipts_root"},
		{"лог с чужим адресом вне bloom", func(h *types.Header, _ types.Transactions, rs types.Receipts) (*types.Header, common.Hash) {
			rs[0].Logs[0].Address = common.HexToAddress("0x99")
			return h, h.Hash()
		}, entity.VerifyHeader, "bloom_address"},
		{"подмена транзакции", func(h *types.Header, txs types.Transactions, rs types.Receipts) (*types.Header, common.Hash) {
			txs[0] = types.NewTx(&types.LegacyTx{Nonce: 9, GasPrice: big.NewInt(1), Gas: 21000})
			return h, h.Hash()
		}, entity.VerifyFull, "tx_root"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, txs, rs := fixture(t)
			hh, want := c.mutate(h, txs, rs)
			err := Block(c.level, hh, want, txs, rs)
			var ve *entity.VerificationError
			require.ErrorAs(t, err, &ve)
			require.Equal(t, c.check, ve.Check)
		})
	}
}

// Атака, не видимая на низшем уровне, должна ловиться на высшем
func TestBlock_LevelsAreNested(t *testing.T) {
	h, txs, rs := fixture(t)
	rs[1].Logs = nil
	require.NoError(t, Block(entity.VerifyHeader, h, h.Hash(), txs, rs), "L1 пропуск лога не видит")
	require.Error(t, Block(entity.VerifyReceipts, h, h.Hash(), txs, rs))
}

func TestLink(t *testing.T) {
	p := &types.Header{Number: big.NewInt(1)}
	c := &types.Header{Number: big.NewInt(2), ParentHash: p.Hash()}
	require.NoError(t, Link(p, c))
	c.ParentHash = common.Hash{1}
	require.Error(t, Link(p, c))
	c.ParentHash = p.Hash()
	c.Number = big.NewInt(5)
	require.Error(t, Link(p, c))
}

func TestLogIndexes_Gap(t *testing.T) {
	h, _, rs := fixture(t)
	rs[1].Logs[0].Index = 5
	require.Error(t, LogIndexes(h, rs))
}
