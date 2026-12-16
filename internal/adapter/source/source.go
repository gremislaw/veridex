// Package source - реализация usecase.BlockSource поверх JSON-RPC. Все ответы
// узла считаются недоверенными и проходят internal/verify на заданном уровне
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/gremislaw/veridex/internal/adapter/rpc"
	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/usecase"
	"github.com/gremislaw/veridex/internal/verify"
)

var _ usecase.BlockSource = (*Source)(nil)

// Client - то, что нужно от JSON-RPC клиента; реализует *rpc.Client
type Client interface {
	Call(ctx context.Context, result any, method string, params ...any) error
	BatchCall(ctx context.Context, calls []rpc.Call) error
}

type Deps struct {
	Client Client
	Level  entity.VerificationLevel
	Filter entity.LogFilter
	// ConfirmationDepth - глубина, на которой блок считается финализированным,
	// если сеть не отдаёт теги safe/finalized
	ConfirmationDepth uint64
}

type Source struct {
	Deps
	// noTags запоминает, что узел не поддерживает теги, чтобы не спрашивать каждый раз
	noTags atomic.Bool
}

func New(d Deps) (*Source, error) {
	if d.Client == nil {
		return nil, errors.New("source: nil client")
	}
	if d.Level > entity.VerifyFull {
		return nil, fmt.Errorf("source: unknown verification level %d", d.Level)
	}
	return &Source{Deps: d}, nil
}

// header - заголовок вместе с хешем, который заявил узел
type header struct {
	types.Header
	claimed common.Hash
}

func (h *header) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, &h.Header); err != nil {
		return err
	}
	var x struct {
		Hash common.Hash `json:"hash"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	h.claimed = x.Hash
	return nil
}

// fullBlock - ответ eth_getBlockByHash(hash, true): нужны только хеш и транзакции
type fullBlock struct {
	Hash         common.Hash        `json:"hash"`
	Transactions types.Transactions `json:"transactions"`
}

func inconsistent(format string, args ...any) error {
	return fmt.Errorf("%w: %s", entity.ErrSourceInconsistent, fmt.Sprintf(format, args...))
}

func (s *Source) ChainID(ctx context.Context) (uint64, error) {
	var id hexutil.Uint64
	if err := s.Client.Call(ctx, &id, "eth_chainId"); err != nil {
		return 0, fmt.Errorf("ChainID: %w", err)
	}
	return uint64(id), nil
}

// checkHeader проверяет присланный заголовок и переводит его в entity.Header.
// На L0 хеш берётся как заявлен, с L1 - пересчитывается
func (s *Source) checkHeader(h *header) (entity.Header, error) {
	if h.Number == nil {
		return entity.Header{}, inconsistent("header without number")
	}
	if s.Level >= entity.VerifyHeader {
		if err := verify.HeaderHash(&h.Header, h.claimed); err != nil {
			return entity.Header{}, err
		}
	}
	return entity.Header{
		Number:     h.Number.Uint64(),
		Hash:       h.claimed,
		ParentHash: h.ParentHash,
		Time:       h.Time,
	}, nil
}

func isNotFound(err error) bool {
	var re *rpc.RPCError
	if !errors.As(err, &re) {
		return false
	}
	m := strings.ToLower(re.Message)
	return strings.Contains(m, "not found") || strings.Contains(m, "unknown block")
}

func (s *Source) Heads(ctx context.Context) (entity.Heads, error) {
	var latest *header
	if err := s.Client.Call(ctx, &latest, "eth_getBlockByNumber", "latest", false); err != nil {
		return entity.Heads{}, fmt.Errorf("Heads latest: %w", err)
	}
	if latest == nil {
		return entity.Heads{}, inconsistent("latest block is null")
	}
	lh, err := s.checkHeader(latest)
	if err != nil {
		return entity.Heads{}, fmt.Errorf("Heads latest: %w", err)
	}
	heads := entity.Heads{Latest: lh}

	if !s.noTags.Load() {
		var safe, fin *header
		calls := []rpc.Call{
			{Method: "eth_getBlockByNumber", Params: []any{"safe", false}, Result: &safe},
			{Method: "eth_getBlockByNumber", Params: []any{"finalized", false}, Result: &fin},
		}
		if err := s.Client.BatchCall(ctx, calls); err != nil {
			return entity.Heads{}, fmt.Errorf("Heads tags: %w", err)
		}
		for i := range calls {
			// JSON-RPC ошибка на теге - узел его не знает; транспортные сбои уже вернулись выше
			var re *rpc.RPCError
			if calls[i].Error != nil && !errors.As(calls[i].Error, &re) {
				return entity.Heads{}, fmt.Errorf("Heads tags: %w", calls[i].Error)
			}
		}
		if safe != nil && calls[0].Error == nil {
			h, err := s.checkHeader(safe)
			if err != nil {
				return entity.Heads{}, fmt.Errorf("Heads safe: %w", err)
			}
			heads.Safe = &h
		}
		if fin != nil && calls[1].Error == nil {
			h, err := s.checkHeader(fin)
			if err != nil {
				return entity.Heads{}, fmt.Errorf("Heads finalized: %w", err)
			}
			heads.Finalized = &h
		}
		if heads.Safe == nil && heads.Finalized == nil {
			s.noTags.Store(true)
		}
	}
	if s.noTags.Load() {
		if err := s.depthFinalized(ctx, &heads); err != nil {
			return entity.Heads{}, err
		}
	}

	for _, h := range []*entity.Header{heads.Safe, heads.Finalized} {
		if h != nil && h.Number > heads.Latest.Number {
			return entity.Heads{}, inconsistent("tag block %d above latest %d", h.Number, heads.Latest.Number)
		}
	}
	return heads, nil
}

// depthFinalized - режим без тегов: finalized = latest - ConfirmationDepth.
// Safe остаётся nil: у такой сети его нет
func (s *Source) depthFinalized(ctx context.Context, heads *entity.Heads) error {
	if s.ConfirmationDepth == 0 || heads.Latest.Number < s.ConfirmationDepth {
		return nil
	}
	hs, err := s.fetchHeaders(ctx, heads.Latest.Number-s.ConfirmationDepth, heads.Latest.Number-s.ConfirmationDepth)
	if err != nil {
		return fmt.Errorf("Heads depth: %w", err)
	}
	if len(hs) == 1 {
		h := hs[0].header
		heads.Finalized = &h
	}
	return nil
}

type checked struct {
	header entity.Header
	raw    *header
}

// fetchHeaders возвращает непрерывный префикс [from, to] с проверенными хешами
func (s *Source) fetchHeaders(ctx context.Context, from, to uint64) ([]checked, error) {
	if from > to {
		return nil, nil
	}
	n := to - from + 1
	raws := make([]*header, n)
	calls := make([]rpc.Call, n)
	for i := range calls {
		calls[i] = rpc.Call{
			Method: "eth_getBlockByNumber",
			Params: []any{hexutil.EncodeUint64(from + uint64(i)), false},
			Result: &raws[i],
		}
	}
	if err := s.Client.BatchCall(ctx, calls); err != nil {
		return nil, err
	}
	var out []checked
	for i := range calls {
		if calls[i].Error != nil {
			if isNotFound(calls[i].Error) {
				break
			}
			return nil, fmt.Errorf("block %d: %w", from+uint64(i), calls[i].Error)
		}
		if raws[i] == nil {
			break
		}
		h, err := s.checkHeader(raws[i])
		if err != nil {
			return nil, err
		}
		if want := from + uint64(i); h.Number != want {
			return nil, inconsistent("asked block %d, got %d", want, h.Number)
		}
		out = append(out, checked{header: h, raw: raws[i]})
	}
	return out, nil
}

func (s *Source) Headers(ctx context.Context, from, to uint64) ([]entity.Header, error) {
	cs, err := s.fetchHeaders(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("Headers: %w", err)
	}
	out := make([]entity.Header, len(cs))
	for i := range cs {
		out[i] = cs[i].header
	}
	return out, nil
}

// details - данные блока сверх заголовка; поля заполняются по уровню
type details struct {
	logs     []*types.Log
	hasLogs  bool
	receipts *types.Receipts
	full     *fullBlock
}

func (s *Source) Blocks(ctx context.Context, from, to uint64) ([]entity.Block, error) {
	hs, err := s.fetchHeaders(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("Blocks: %w", err)
	}
	if s.Level >= entity.VerifyHeader {
		for i := 1; i < len(hs); i++ {
			if err := verify.Link(&hs[i-1].raw.Header, &hs[i].raw.Header); err != nil {
				return nil, fmt.Errorf("Blocks: %w: %w", entity.ErrSourceInconsistent, err)
			}
		}
	}
	if len(hs) == 0 {
		return nil, nil
	}

	ds, n, err := s.fetchDetails(ctx, hs)
	if err != nil {
		return nil, fmt.Errorf("Blocks: %w", err)
	}
	out := make([]entity.Block, 0, n)
	for i := 0; i < n; i++ {
		b, err := s.build(hs[i], ds[i])
		if err != nil {
			return nil, fmt.Errorf("Blocks: %w", err)
		}
		out = append(out, b)
	}
	return out, nil
}

// fetchDetails запрашивает данные блоков по хешу (не по номеру, чтобы реорг
// между запросами не подмешал чужой блок) и возвращает число блоков в
// непрерывном префиксе, у которых данные нашлись
func (s *Source) fetchDetails(ctx context.Context, hs []checked) ([]details, int, error) {
	ds := make([]details, len(hs))
	var calls []rpc.Call
	// owner[i] - индекс блока для calls[i]
	var owner []int
	var missing func(i int) bool

	add := func(i int, method string, result any, params ...any) {
		calls = append(calls, rpc.Call{Method: method, Params: params, Result: result})
		owner = append(owner, i)
	}
	for i, h := range hs {
		hash := h.header.Hash
		switch {
		case s.Level >= entity.VerifyReceipts:
			add(i, "eth_getBlockReceipts", &ds[i].receipts, hash)
			if s.Level >= entity.VerifyFull {
				add(i, "eth_getBlockByHash", &ds[i].full, hash, true)
			}
		default:
			add(i, "eth_getLogs", &ds[i].logs, map[string]any{"blockHash": hash})
		}
	}
	if err := s.Client.BatchCall(ctx, calls); err != nil {
		return nil, 0, err
	}

	absent := make([]bool, len(hs))
	for j := range calls {
		i := owner[j]
		if err := calls[j].Error; err != nil {
			if isNotFound(err) {
				absent[i] = true
				continue
			}
			return nil, 0, fmt.Errorf("block %d %s: %w", hs[i].header.Number, calls[j].Method, err)
		}
	}
	missing = func(i int) bool {
		switch {
		case absent[i]:
			return true
		case s.Level >= entity.VerifyFull && ds[i].full == nil:
			return true
		case s.Level >= entity.VerifyReceipts && ds[i].receipts == nil:
			return true
		}
		return false
	}
	n := 0
	for n < len(hs) && !missing(n) {
		n++
	}
	return ds, n, nil
}

func (s *Source) build(c checked, d details) (entity.Block, error) {
	h := &c.raw.Header
	hash, number := c.header.Hash, c.header.Number

	var txs types.Transactions
	var rs types.Receipts
	switch {
	case s.Level >= entity.VerifyReceipts:
		rs = *d.receipts
		if d.full != nil {
			if d.full.Hash != hash {
				return entity.Block{}, inconsistent("block %d: txs response is for %s, want %s", number, d.full.Hash, hash)
			}
			txs = d.full.Transactions
		}
	default:
		for _, l := range d.logs {
			if l.BlockHash != hash || l.BlockNumber != number {
				return entity.Block{}, inconsistent("block %d: log of block %d %s", number, l.BlockNumber, l.BlockHash)
			}
		}
		// логи без квитанций: для Bloom достаточно одной обёртки
		rs = types.Receipts{{Logs: d.logs}}
	}

	if err := verify.Block(s.Level, h, hash, txs, rs); err != nil {
		return entity.Block{}, err
	}

	b := entity.Block{
		Header:       c.header,
		ReceiptsRoot: h.ReceiptHash,
		TxRoot:       h.TxHash,
		GasUsed:      h.GasUsed,
		BaseFee:      h.BaseFee,
		Verification: s.Level,
		Finality:     entity.FinalityUnsafe,
	}
	switch {
	case s.Level >= entity.VerifyReceipts:
		b.TxCount = len(rs)
		for i, r := range rs {
			txHash := r.TxHash
			if s.Level >= entity.VerifyFull {
				txHash = txs[i].Hash() // доказан корнем транзакций
			}
			for _, l := range r.Logs {
				b.LogCount++
				if log := toLog(l, number, hash, txHash, uint(i)); s.Filter.Match(log) {
					b.Logs = append(b.Logs, log)
				}
			}
		}
	default:
		for _, l := range d.logs {
			b.LogCount++
			if log := toLog(l, number, hash, l.TxHash, l.TxIndex); s.Filter.Match(log) {
				b.Logs = append(b.Logs, log)
			}
		}
	}
	return b, nil
}

func toLog(l *types.Log, number uint64, hash, txHash common.Hash, txIndex uint) entity.Log {
	return entity.Log{
		BlockNumber: number,
		BlockHash:   hash,
		LogIndex:    l.Index,
		TxHash:      txHash,
		TxIndex:     txIndex,
		Address:     l.Address,
		Topics:      append([]common.Hash(nil), l.Topics...),
		Data:        append([]byte(nil), l.Data...),
	}
}
