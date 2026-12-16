package chainsim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

// rpcError - ошибка JSON-RPC с кодом
type rpcError struct {
	code int
	msg  string
}

func (e *rpcError) Error() string  { return e.msg }
func (e *rpcError) ErrorCode() int { return e.code }

var errNoFinality = &rpcError{code: -32602, msg: "safe/finalized block tags are not supported"}

// ethAPI - сервис пространства имён eth
type ethAPI struct{ s *Sim }

func (a *ethAPI) ChainId() *hexutil.Big {
	return (*hexutil.Big)(new(big.Int).SetUint64(a.s.cfg.ChainID))
}

func (a *ethAPI) BlockNumber() hexutil.Uint64 {
	a.s.mu.RLock()
	defer a.s.mu.RUnlock()
	return hexutil.Uint64(a.s.viewHeadLocked())
}

func (a *ethAPI) GetBlockByNumber(num rpc.BlockNumber, full bool) (map[string]json.RawMessage, error) {
	a.s.mu.RLock()
	defer a.s.mu.RUnlock()
	b, err := a.s.byNumberLocked(num)
	if err != nil || b == nil {
		return nil, err
	}
	return a.s.formatBlock(a.s.present(b), full), nil
}

func (a *ethAPI) GetBlockByHash(hash common.Hash, full bool) map[string]json.RawMessage {
	a.s.mu.RLock()
	defer a.s.mu.RUnlock()
	b := a.s.byHashLocked(hash)
	if b == nil {
		return nil
	}
	return a.s.formatBlock(a.s.present(b), full)
}

func (a *ethAPI) GetBlockReceipts(id rpc.BlockNumberOrHash) (types.Receipts, error) {
	a.s.mu.RLock()
	defer a.s.mu.RUnlock()
	var b *Block
	if h, ok := id.Hash(); ok {
		b = a.s.byHashLocked(h)
	} else {
		n, _ := id.Number()
		var err error
		if b, err = a.s.byNumberLocked(n); err != nil {
			return nil, err
		}
	}
	if b == nil {
		return nil, nil
	}
	return a.s.present(b).Receipts, nil
}

func (a *ethAPI) GetLogs(q logsQuery) ([]*types.Log, error) {
	a.s.mu.RLock()
	defer a.s.mu.RUnlock()
	s := a.s
	var blocks []*Block
	if q.BlockHash != nil {
		b := s.byHashLocked(*q.BlockHash)
		if b == nil {
			return nil, &rpcError{code: -32000, msg: "unknown block"}
		}
		blocks = []*Block{b}
	} else {
		view := s.viewHeadLocked()
		from, to := rpc.LatestBlockNumber, rpc.LatestBlockNumber
		if q.FromBlock != nil {
			from = *q.FromBlock
		}
		if q.ToBlock != nil {
			to = *q.ToBlock
		}
		f, err := s.resolveLocked(from)
		if err != nil {
			return nil, err
		}
		t, err := s.resolveLocked(to)
		if err != nil {
			return nil, err
		}
		t = min(t, view)
		if f > t {
			if f > view {
				return []*types.Log{}, nil
			}
			return nil, &rpcError{code: -32000, msg: "invalid block range"}
		}
		for n := f; n <= t; n++ {
			blocks = append(blocks, s.chain[n])
		}
	}
	out := []*types.Log{}
	for _, b := range blocks {
		for _, r := range s.present(b).Receipts {
			for _, l := range r.Logs {
				if q.match(l) {
					out = append(out, l)
				}
			}
		}
	}
	return out, nil
}

// NewHeads - подписка eth_subscribe("newHeads")
func (a *ethAPI) NewHeads(ctx context.Context) (*rpc.Subscription, error) {
	notifier, ok := rpc.NotifierFromContext(ctx)
	if !ok {
		return nil, rpc.ErrNotificationsUnsupported
	}
	sub := notifier.CreateSubscription()
	ch, cancel := a.s.subscribe()
	go func() {
		defer cancel()
		for {
			select {
			case h := <-ch:
				_ = notifier.Notify(sub.ID, h)
			case <-sub.Err():
				return
			}
		}
	}()
	return sub, nil
}

// resolveLocked переводит тег или номер в высоту с учётом видимой головы
func (s *Sim) resolveLocked(n rpc.BlockNumber) (uint64, error) {
	view := s.viewHeadLocked()
	switch n {
	case rpc.LatestBlockNumber, rpc.PendingBlockNumber:
		return view, nil
	case rpc.SafeBlockNumber, rpc.FinalizedBlockNumber:
		if s.cfg.NoFinality {
			return 0, errNoFinality
		}
		if n == rpc.SafeBlockNumber {
			return min(s.safe, view), nil
		}
		return min(s.finalized, view), nil
	}
	if n < 0 {
		return 0, &rpcError{code: -32602, msg: fmt.Sprintf("invalid block number %d", n)}
	}
	return uint64(n), nil
}

// byNumberLocked: nil без ошибки - высота выше видимой головы (JSON null)
func (s *Sim) byNumberLocked(n rpc.BlockNumber) (*Block, error) {
	h, err := s.resolveLocked(n)
	if err != nil {
		return nil, err
	}
	if h > s.viewHeadLocked() {
		return nil, nil
	}
	return s.chain[h], nil
}

// byHashLocked находит и осиротевшие блоки, но не те, что выше видимой головы реплики
func (s *Sim) byHashLocked(h common.Hash) *Block {
	b := s.byHash[h]
	if b == nil || b.Number() > s.viewHeadLocked() {
		return nil
	}
	return b
}

// formatBlock собирает JSON блока в формате eth_getBlockBy*
func (s *Sim) formatBlock(b *Block, full bool) map[string]json.RawMessage {
	raw, _ := json.Marshal(b.Header)
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &m)
	// заявленный хеш может не совпадать с хешем заголовка (подмена)
	set(m, "hash", b.Hash)
	set(m, "uncles", []common.Hash{})
	set(m, "size", hexutil.Uint64(types.NewBlockWithHeader(b.Header).WithBody(types.Body{Transactions: b.Txs}).Size()))
	if !full {
		hashes := make([]common.Hash, len(b.Txs))
		for i, tx := range b.Txs {
			hashes[i] = tx.Hash()
		}
		set(m, "transactions", hashes)
		return m
	}
	txs := make([]map[string]json.RawMessage, len(b.Txs))
	for i, tx := range b.Txs {
		txm := map[string]json.RawMessage{}
		txr, _ := json.Marshal(tx)
		_ = json.Unmarshal(txr, &txm)
		from, _ := types.Sender(s.signer, tx)
		set(txm, "from", from)
		set(txm, "blockHash", b.Hash)
		set(txm, "blockNumber", hexutil.Uint64(b.Number()))
		set(txm, "transactionIndex", hexutil.Uint64(i))
		txs[i] = txm
	}
	set(m, "transactions", txs)
	return m
}

func set(m map[string]json.RawMessage, k string, v any) {
	raw, _ := json.Marshal(v)
	m[k] = raw
}

// logsQuery - фильтр eth_getLogs
type logsQuery struct {
	FromBlock, ToBlock *rpc.BlockNumber
	BlockHash          *common.Hash
	Addresses          []common.Address
	Topics             [][]common.Hash
}

func (q *logsQuery) UnmarshalJSON(data []byte) error {
	var raw struct {
		FromBlock *rpc.BlockNumber  `json:"fromBlock"`
		ToBlock   *rpc.BlockNumber  `json:"toBlock"`
		BlockHash *common.Hash      `json:"blockHash"`
		Address   json.RawMessage   `json:"address"`
		Topics    []json.RawMessage `json:"topics"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.BlockHash != nil && (raw.FromBlock != nil || raw.ToBlock != nil) {
		return errors.New("cannot specify both blockHash and fromBlock/toBlock")
	}
	q.FromBlock, q.ToBlock, q.BlockHash = raw.FromBlock, raw.ToBlock, raw.BlockHash
	var err error
	if q.Addresses, err = oneOrMany[common.Address](raw.Address); err != nil {
		return fmt.Errorf("address: %w", err)
	}
	for i, t := range raw.Topics {
		hs, err := oneOrMany[common.Hash](t)
		if err != nil {
			return fmt.Errorf("topics[%d]: %w", i, err)
		}
		q.Topics = append(q.Topics, hs)
	}
	return nil
}

// oneOrMany разбирает null | "x" | ["x", ...]; пусто = «любое»
func oneOrMany[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var many []T
	if raw[0] == '[' {
		return many, json.Unmarshal(raw, &many)
	}
	var one T
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, err
	}
	return []T{one}, nil
}

func (q *logsQuery) match(l *types.Log) bool {
	if len(q.Addresses) > 0 {
		ok := false
		for _, a := range q.Addresses {
			ok = ok || a == l.Address
		}
		if !ok {
			return false
		}
	}
	if len(q.Topics) > len(l.Topics) {
		return false
	}
	for i, alts := range q.Topics {
		if len(alts) == 0 {
			continue
		}
		ok := false
		for _, t := range alts {
			ok = ok || t == l.Topics[i]
		}
		if !ok {
			return false
		}
	}
	return true
}
