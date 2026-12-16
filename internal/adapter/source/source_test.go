package source

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	"github.com/gremislaw/veridex/internal/adapter/rpc"
	"github.com/gremislaw/veridex/internal/entity"
)

var (
	addrA  = common.HexToAddress("0xa1")
	addrB  = common.HexToAddress("0xb2")
	topicX = common.HexToHash("0xaa")
	topicY = common.HexToHash("0xbb")
)

type testBlock struct {
	header *types.Header
	txs    types.Transactions
	rs     types.Receipts
}

// fakeNode - узел с согласованной цепочкой; hook позволяет подменить ответ
type fakeNode struct {
	mu       sync.Mutex
	chainID  uint64
	blocks   []*testBlock // blocks[i] - высота i
	byHash   map[common.Hash]*testBlock
	noTags   bool
	finalNum uint64
	// hook вызывается до стандартной обработки; вернув ok, отвечает вместо неё
	hook func(method string, params []json.RawMessage) (result any, ok bool)
}

func buildChain(n int) []*testBlock {
	var chain []*testBlock
	var parent common.Hash
	for num := 0; num < n; num++ {
		txs := types.Transactions{
			types.NewTx(&types.LegacyTx{Nonce: uint64(num * 2), GasPrice: big.NewInt(1), Gas: 21000}),
			types.NewTx(&types.LegacyTx{Nonce: uint64(num*2 + 1), GasPrice: big.NewInt(1), Gas: 21000}),
		}
		rs := make(types.Receipts, len(txs))
		var all []*types.Log
		var idx uint
		for i, tx := range txs {
			addr, topic := addrA, topicX
			if i == 1 {
				addr, topic = addrB, topicY
			}
			l := &types.Log{Address: addr, Topics: []common.Hash{topic}, Data: []byte{byte(num), byte(i)}, Index: idx, TxHash: tx.Hash(), TxIndex: uint(i)}
			idx++
			rs[i] = &types.Receipt{Status: 1, CumulativeGasUsed: uint64(21000 * (i + 1)), TxHash: tx.Hash(), Logs: []*types.Log{l}}
			rs[i].Bloom = types.CreateBloom(rs[i])
			all = append(all, l)
		}
		h := &types.Header{
			Number: big.NewInt(int64(num)), ParentHash: parent, Difficulty: big.NewInt(0), Time: uint64(1000 + num),
			Bloom:       types.CreateBloom(&types.Receipt{Logs: all}),
			ReceiptHash: types.DeriveSha(rs, trie.NewStackTrie(nil)),
			TxHash:      types.DeriveSha(txs, trie.NewStackTrie(nil)),
			GasUsed:     42000, BaseFee: big.NewInt(7),
		}
		hash := h.Hash()
		for _, l := range all {
			l.BlockHash, l.BlockNumber = hash, uint64(num)
		}
		chain = append(chain, &testBlock{header: h, txs: txs, rs: rs})
		parent = hash
	}
	return chain
}

func newNode(t *testing.T, n int) (*fakeNode, *Source, func(level entity.VerificationLevel, f entity.LogFilter, depth uint64) *Source) {
	t.Helper()
	node := &fakeNode{chainID: 1, blocks: buildChain(n), byHash: map[common.Hash]*testBlock{}, finalNum: uint64(n - 3)}
	for _, b := range node.blocks {
		node.byHash[b.header.Hash()] = b
	}
	srv := httptest.NewServer(node)
	t.Cleanup(srv.Close)
	cl, err := rpc.New(rpc.Config{URL: srv.URL})
	require.NoError(t, err)
	mk := func(level entity.VerificationLevel, f entity.LogFilter, depth uint64) *Source {
		s, err := New(Deps{Client: cl, Level: level, Filter: f, ConfirmationDepth: depth})
		require.NoError(t, err)
		return s
	}
	return node, mk(entity.VerifyFull, entity.LogFilter{}, 0), mk
}

type rpcReq struct {
	ID     uint64            `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

func (n *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&raw)
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		var reqs []rpcReq
		_ = json.Unmarshal(raw, &reqs)
		out := make([]any, len(reqs))
		for i, q := range reqs {
			out[i] = n.handle(q)
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	var q rpcReq
	_ = json.Unmarshal(raw, &q)
	_ = json.NewEncoder(w).Encode(n.handle(q))
}

func (n *fakeNode) handle(q rpcReq) map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	res, rerr := n.result(q)
	if rerr != nil {
		return map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": rerr}
	}
	return map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": res}
}

func (n *fakeNode) result(q rpcReq) (any, map[string]any) {
	if n.hook != nil {
		if res, ok := n.hook(q.Method, q.Params); ok {
			return res, nil
		}
	}
	str := func(i int) string { var s string; _ = json.Unmarshal(q.Params[i], &s); return s }
	switch q.Method {
	case "eth_chainId":
		return hexutil.Uint64(n.chainID), nil
	case "eth_getBlockByNumber":
		var b *testBlock
		switch tag := str(0); tag {
		case "latest":
			b = n.blocks[len(n.blocks)-1]
		case "safe", "finalized":
			if n.noTags {
				return nil, map[string]any{"code": -32602, "message": "invalid argument 0: hex string without 0x prefix"}
			}
			b = n.blocks[n.finalNum]
		default:
			num, err := hexutil.DecodeUint64(tag)
			if err != nil {
				return nil, map[string]any{"code": -32602, "message": err.Error()}
			}
			if num >= uint64(len(n.blocks)) {
				return nil, nil
			}
			b = n.blocks[num]
		}
		return b.header, nil
	case "eth_getBlockByHash":
		b := n.byHash[common.HexToHash(str(0))]
		if b == nil {
			return nil, nil
		}
		return map[string]any{"hash": b.header.Hash(), "transactions": b.txs}, nil
	case "eth_getBlockReceipts":
		b := n.byHash[common.HexToHash(str(0))]
		if b == nil {
			return nil, nil
		}
		return b.rs, nil
	case "eth_getLogs":
		var f struct {
			BlockHash common.Hash `json:"blockHash"`
		}
		_ = json.Unmarshal(q.Params[0], &f)
		b := n.byHash[f.BlockHash]
		if b == nil {
			return nil, map[string]any{"code": -32000, "message": "unknown block"}
		}
		logs := []*types.Log{}
		for _, r := range b.rs {
			logs = append(logs, r.Logs...)
		}
		return logs, nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found"}
}

func TestChainID(t *testing.T) {
	_, s, _ := newNode(t, 10)
	id, err := s.ChainID(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, id)
}

func TestBlocks_AllLevels(t *testing.T) {
	_, _, mk := newNode(t, 10)
	for _, level := range []entity.VerificationLevel{entity.VerifyNone, entity.VerifyHeader, entity.VerifyReceipts, entity.VerifyFull} {
		t.Run(level.String(), func(t *testing.T) {
			bs, err := mk(level, entity.LogFilter{}, 0).Blocks(context.Background(), 2, 6)
			require.NoError(t, err)
			require.Len(t, bs, 5)
			for i, b := range bs {
				require.EqualValues(t, 2+i, b.Number)
				require.Equal(t, level, b.Verification)
				require.Equal(t, 2, b.LogCount)
				require.Len(t, b.Logs, 2)
				require.Equal(t, []byte{byte(b.Number), 1}, b.Logs[1].Data)
				require.EqualValues(t, 1, b.Logs[1].LogIndex)
				require.EqualValues(t, 1, b.Logs[1].TxIndex)
				require.Equal(t, b.Hash, b.Logs[0].BlockHash)
				require.Equal(t, big.NewInt(7), b.BaseFee)
				if i > 0 {
					require.Equal(t, bs[i-1].Hash, b.ParentHash)
				}
			}
			if level >= entity.VerifyReceipts {
				require.Equal(t, 2, bs[0].TxCount)
			}
		})
	}
}

func TestBlocks_Filter(t *testing.T) {
	_, _, mk := newNode(t, 5)
	bs, err := mk(entity.VerifyReceipts, entity.LogFilter{Addresses: []common.Address{addrB}}, 0).Blocks(context.Background(), 1, 3)
	require.NoError(t, err)
	for _, b := range bs {
		require.Equal(t, 2, b.LogCount, "LogCount считается до фильтра")
		require.Len(t, b.Logs, 1)
		require.Equal(t, addrB, b.Logs[0].Address)
	}
	bs, err = mk(entity.VerifyHeader, entity.LogFilter{Topics0: []common.Hash{topicX}}, 0).Blocks(context.Background(), 1, 3)
	require.NoError(t, err)
	require.Len(t, bs[0].Logs, 1)
	require.Equal(t, addrA, bs[0].Logs[0].Address)
}

func TestBlocks_Prefix(t *testing.T) {
	_, s, _ := newNode(t, 6)
	bs, err := s.Blocks(context.Background(), 4, 9)
	require.NoError(t, err)
	require.Len(t, bs, 2)
	hs, err := s.Headers(context.Background(), 6, 9)
	require.NoError(t, err)
	require.Empty(t, hs)
	bs, err = s.Blocks(context.Background(), 8, 9)
	require.NoError(t, err)
	require.Empty(t, bs)
}

func TestBlocks_PrefixWhenDetailsMissing(t *testing.T) {
	node, s, _ := newNode(t, 8)
	gone := node.blocks[4].header.Hash()
	node.hook = func(method string, params []json.RawMessage) (any, bool) {
		if method == "eth_getBlockReceipts" && strings.Contains(string(params[0]), gone.Hex()) {
			return nil, true
		}
		return nil, false
	}
	bs, err := s.Blocks(context.Background(), 2, 7)
	require.NoError(t, err)
	require.Len(t, bs, 2)
}

func TestHeaders(t *testing.T) {
	_, s, _ := newNode(t, 6)
	hs, err := s.Headers(context.Background(), 1, 4)
	require.NoError(t, err)
	require.Len(t, hs, 4)
}

func TestHeads_Tags(t *testing.T) {
	node, s, _ := newNode(t, 10)
	h, err := s.Heads(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 9, h.Latest.Number)
	require.NotNil(t, h.Safe)
	require.NotNil(t, h.Finalized)
	require.EqualValues(t, 7, h.Finalized.Number)
	require.Equal(t, node.blocks[7].header.Hash(), h.Finalized.Hash)
}

func TestHeads_DepthMode(t *testing.T) {
	node, _, mk := newNode(t, 100)
	node.noTags = true
	s := mk(entity.VerifyFull, entity.LogFilter{}, 64)
	h, err := s.Heads(context.Background())
	require.NoError(t, err)
	require.Nil(t, h.Safe)
	require.NotNil(t, h.Finalized)
	require.EqualValues(t, 99-64, h.Finalized.Number)

	// без глубины finalized неизвестен
	h, err = mk(entity.VerifyFull, entity.LogFilter{}, 0).Heads(context.Background())
	require.NoError(t, err)
	require.Nil(t, h.Finalized)
}

func TestHeads_TagAboveLatest(t *testing.T) {
	node, s, _ := newNode(t, 10)
	node.finalNum = 9
	node.hook = func(method string, params []json.RawMessage) (any, bool) {
		if method == "eth_getBlockByNumber" && string(params[0]) == `"latest"` {
			return node.blocks[5].header, true // отстающая реплика
		}
		return nil, false
	}
	_, err := s.Heads(context.Background())
	require.ErrorIs(t, err, entity.ErrSourceInconsistent)
}

func asVerr(t *testing.T, err error, check string) {
	t.Helper()
	var ve *entity.VerificationError
	require.ErrorAs(t, err, &ve)
	require.Equal(t, check, ve.Check)
}

func TestBlocks_Attacks(t *testing.T) {
	ctx := context.Background()

	t.Run("подмена заголовка", func(t *testing.T) {
		node, s, _ := newNode(t, 6)
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			if method == "eth_getBlockByNumber" && string(params[0]) == `"0x3"` {
				c := types.CopyHeader(node.blocks[3].header)
				c.GasUsed++
				// хеш в поле hash остаётся прежним: заголовок подменён, а хеш нет
				b, _ := json.Marshal(c)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				m["hash"] = node.blocks[3].header.Hash()
				return m, true
			}
			return nil, false
		}
		_, err := s.Blocks(ctx, 1, 5)
		asVerr(t, err, "header_hash")
	})

	t.Run("подмена data лога", func(t *testing.T) {
		node, s, _ := newNode(t, 6)
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			if method == "eth_getBlockReceipts" && strings.Contains(string(params[0]), node.blocks[2].header.Hash().Hex()) {
				rs := make(types.Receipts, len(node.blocks[2].rs))
				for i, r := range node.blocks[2].rs {
					c := *r
					l := *r.Logs[0]
					l.Data = []byte{0xff}
					c.Logs = []*types.Log{&l}
					rs[i] = &c
				}
				return rs, true
			}
			return nil, false
		}
		_, err := s.Blocks(ctx, 1, 4)
		asVerr(t, err, "receipts_root")
	})

	t.Run("сокрытие лога ловится на L2, но не на L1", func(t *testing.T) {
		node, _, mk := newNode(t, 6)
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			switch method {
			case "eth_getLogs":
				return []*types.Log{}, true
			case "eth_getBlockReceipts":
				rs := make(types.Receipts, 2)
				for i := range rs {
					c := *node.blocks[1].rs[i]
					c.Logs = []*types.Log{}
					rs[i] = &c
				}
				return rs, true
			}
			return nil, false
		}
		bs, err := mk(entity.VerifyHeader, entity.LogFilter{}, 0).Blocks(ctx, 1, 1)
		require.NoError(t, err)
		require.Empty(t, bs[0].Logs)
		_, err = mk(entity.VerifyReceipts, entity.LogFilter{}, 0).Blocks(ctx, 1, 1)
		asVerr(t, err, "receipts_root")
	})

	t.Run("лог вне bloom", func(t *testing.T) {
		node, _, mk := newNode(t, 4)
		node.hook = func(method string, _ []json.RawMessage) (any, bool) {
			if method == "eth_getLogs" {
				l := *node.blocks[1].rs[0].Logs[0]
				l.Address = common.HexToAddress("0x99")
				return []*types.Log{&l}, true
			}
			return nil, false
		}
		_, err := mk(entity.VerifyHeader, entity.LogFilter{}, 0).Blocks(ctx, 1, 1)
		asVerr(t, err, "bloom_address")
	})

	t.Run("подмена транзакции", func(t *testing.T) {
		node, s, _ := newNode(t, 4)
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			if method == "eth_getBlockByHash" {
				b := node.blocks[2]
				txs := types.Transactions{b.txs[0], types.NewTx(&types.LegacyTx{Nonce: 999, GasPrice: big.NewInt(1), Gas: 21000})}
				return map[string]any{"hash": b.header.Hash(), "transactions": txs}, true
			}
			return nil, false
		}
		_, err := s.Blocks(ctx, 2, 2)
		asVerr(t, err, "tx_root")
	})

	t.Run("несвязные заголовки", func(t *testing.T) {
		node, s, _ := newNode(t, 6)
		other := buildChain(6)
		// подменяем блок 3 блоком из другой цепочки с теми же содержимым, но иным parentHash
		h := types.CopyHeader(other[3].header)
		h.ParentHash = common.Hash{0x1}
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			if method == "eth_getBlockByNumber" && string(params[0]) == `"0x3"` {
				return h, true
			}
			return nil, false
		}
		_, err := s.Blocks(ctx, 1, 5)
		require.ErrorIs(t, err, entity.ErrSourceInconsistent)
	})

	t.Run("узел отвечает не тем номером", func(t *testing.T) {
		node, s, _ := newNode(t, 6)
		node.hook = func(method string, params []json.RawMessage) (any, bool) {
			if method == "eth_getBlockByNumber" && string(params[0]) == `"0x3"` {
				return node.blocks[2].header, true
			}
			return nil, false
		}
		_, err := s.Headers(ctx, 3, 3)
		require.ErrorIs(t, err, entity.ErrSourceInconsistent)
	})

	t.Run("лог чужого блока на L1", func(t *testing.T) {
		node, _, mk := newNode(t, 6)
		node.hook = func(method string, _ []json.RawMessage) (any, bool) {
			if method == "eth_getLogs" {
				return node.blocks[2].rs[0].Logs, true
			}
			return nil, false
		}
		_, err := mk(entity.VerifyHeader, entity.LogFilter{}, 0).Blocks(ctx, 1, 1)
		require.ErrorIs(t, err, entity.ErrSourceInconsistent)
	})
}

func TestNew_Validation(t *testing.T) {
	_, err := New(Deps{})
	require.Error(t, err)
}
