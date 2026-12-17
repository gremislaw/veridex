// Package handler - REST API поверх хранилища цепочки. Каждый ответ содержит
// as_of: клиент видит, какие данные ещё могут измениться при реорганизации
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/repo"
)

const (
	defaultLimit = 100
	maxLimit     = 1000
	maxReorgs    = 200
)

// Store - то, что API читает из хранилища цепочки
type Store interface {
	State(ctx context.Context) (entity.SyncState, error)
	Block(ctx context.Context, n uint64) (entity.Block, error)
	Reorgs(ctx context.Context, limit int) ([]entity.Reorg, error)
}

type Handler struct {
	store Store
	logs  repo.LogReader
	log   *slog.Logger
}

func New(store Store, logs repo.LogReader, log *slog.Logger) *Handler {
	return &Handler{store: store, logs: logs, log: log}
}

// Router собирает маршруты API
func (h *Handler) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /v1/status", h.status)
	mux.HandleFunc("GET /v1/blocks/{number}", h.block)
	mux.HandleFunc("GET /v1/logs", h.logsList)
	mux.HandleFunc("GET /v1/reorgs", h.reorgs)
	return mux
}

type ref struct {
	Number uint64 `json:"number"`
	Hash   string `json:"hash"`
}

func toRef(b *entity.BlockRef) *ref {
	if b == nil {
		return nil
	}
	return &ref{Number: b.Number, Hash: b.Hash.Hex()}
}

type asOf struct {
	Tip       *ref `json:"tip"`
	Safe      *ref `json:"safe"`
	Finalized *ref `json:"finalized"`
}

func (h *Handler) asOf(ctx context.Context) (entity.SyncState, asOf, error) {
	st, err := h.store.State(ctx)
	if err != nil {
		return st, asOf{}, err
	}
	return st, asOf{Tip: toRef(st.Tip), Safe: toRef(st.Safe), Finalized: toRef(st.Finalized)}, nil
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	st, as, err := h.asOf(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	lag := uint64(0)
	if st.Tip != nil && st.SourceHeads.Latest > st.Tip.Number {
		lag = st.SourceHeads.Latest - st.Tip.Number
	}
	h.write(w, http.StatusOK, map[string]any{
		"chain_id":      st.ChainID,
		"as_of":         as,
		"source_heads":  st.SourceHeads,
		"lag_blocks":    lag,
		"halted_reason": st.HaltedReason,
		"updated_at":    st.UpdatedAt,
	})
}

type logJSON struct {
	BlockNumber uint64   `json:"block_number"`
	BlockHash   string   `json:"block_hash"`
	LogIndex    uint     `json:"log_index"`
	TxHash      string   `json:"tx_hash"`
	TxIndex     uint     `json:"tx_index"`
	Address     string   `json:"address"`
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
}

func toLogJSON(l entity.Log) logJSON {
	topics := make([]string, len(l.Topics))
	for i, t := range l.Topics {
		topics[i] = t.Hex()
	}
	return logJSON{
		BlockNumber: l.BlockNumber, BlockHash: l.BlockHash.Hex(), LogIndex: l.LogIndex,
		TxHash: l.TxHash.Hex(), TxIndex: l.TxIndex, Address: l.Address.Hex(),
		Topics: topics, Data: hexutil.Encode(l.Data),
	}
}

func (h *Handler) block(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseUint(r.PathValue("number"), 10, 64)
	if err != nil {
		h.bad(w, "number: ожидается целое неотрицательное число")
		return
	}
	_, as, err := h.asOf(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	b, err := h.store.Block(r.Context(), n)
	if err != nil {
		h.fail(w, err)
		return
	}
	logs := make([]logJSON, len(b.Logs))
	for i, l := range b.Logs {
		logs[i] = toLogJSON(l)
	}
	h.write(w, http.StatusOK, map[string]any{
		"as_of": as,
		"block": map[string]any{
			"number":        b.Number,
			"hash":          b.Hash.Hex(),
			"parent_hash":   b.ParentHash.Hex(),
			"time":          b.Time,
			"receipts_root": b.ReceiptsRoot.Hex(),
			"tx_root":       b.TxRoot.Hex(),
			"gas_used":      b.GasUsed,
			"tx_count":      b.TxCount,
			"log_count":     b.LogCount,
			"verification":  b.Verification.String(),
			"finality":      b.Finality.String(),
			"logs":          logs,
		},
	})
}

func (h *Handler) logsList(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	q := repo.LogQuery{ToBlock: 1<<63 - 1, Limit: defaultLimit}

	if v := qv.Get("from_block"); v != "" {
		n, err := strconv.ParseUint(v, 10, 63)
		if err != nil {
			h.bad(w, "from_block: ожидается номер блока")
			return
		}
		q.FromBlock = n
	}
	if v := qv.Get("to_block"); v != "" {
		n, err := strconv.ParseUint(v, 10, 63)
		if err != nil {
			h.bad(w, "to_block: ожидается номер блока")
			return
		}
		q.ToBlock = n
	}
	if q.FromBlock > q.ToBlock {
		h.bad(w, "from_block больше to_block")
		return
	}
	if v := qv.Get("address"); v != "" {
		if !common.IsHexAddress(v) {
			h.bad(w, "address: ожидается 0x-адрес")
			return
		}
		a := common.HexToAddress(v)
		q.Address = &a
	}
	if v := qv.Get("topic0"); v != "" {
		b, err := hexutil.Decode(v)
		if err != nil || len(b) != common.HashLength {
			h.bad(w, "topic0: ожидается 32-байтный 0x-хеш")
			return
		}
		t := common.BytesToHash(b)
		q.Topic0 = &t
	}
	if v := qv.Get("finality"); v != "" {
		f, err := entity.ParseFinality(v)
		if err != nil {
			h.bad(w, "finality: допустимы latest, safe, finalized")
			return
		}
		q.MinFinality = f
	}
	if v := qv.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			h.bad(w, "limit: от 1 до "+strconv.Itoa(maxLimit))
			return
		}
		q.Limit = n
	}
	if v := qv.Get("cursor"); v != "" {
		c, err := decodeCursor(v)
		if err != nil {
			h.bad(w, "cursor: неверный курсор")
			return
		}
		q.After = &c
	}

	_, as, err := h.asOf(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	logs, err := h.logs.Logs(r.Context(), q)
	if err != nil {
		h.fail(w, err)
		return
	}
	next := ""
	if len(logs) > q.Limit {
		logs = logs[:q.Limit]
		last := logs[len(logs)-1]
		next = encodeCursor(repo.LogCursor{BlockNumber: last.BlockNumber, LogIndex: last.LogIndex})
	}
	items := make([]logJSON, len(logs))
	for i, l := range logs {
		items[i] = toLogJSON(l)
	}
	h.write(w, http.StatusOK, map[string]any{"as_of": as, "logs": items, "next_cursor": next})
}

func (h *Handler) reorgs(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxReorgs {
			h.bad(w, "limit: от 1 до "+strconv.Itoa(maxReorgs))
			return
		}
		limit = n
	}
	_, as, err := h.asOf(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	rs, err := h.store.Reorgs(r.Context(), limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	items := make([]map[string]any, len(rs))
	for i, x := range rs {
		orphaned := make([]string, len(x.Orphaned))
		for j, o := range x.Orphaned {
			orphaned[j] = o.Hex()
		}
		items[i] = map[string]any{
			"id":           x.ID,
			"detected_at":  x.DetectedAt,
			"old_tip":      toRef(&x.OldTip),
			"new_tip":      toRef(&x.NewTip),
			"ancestor":     toRef(&x.Ancestor),
			"depth":        x.Depth,
			"orphaned":     orphaned,
			"logs_removed": x.LogsRemoved,
		}
	}
	h.write(w, http.StatusOK, map[string]any{"as_of": as, "reorgs": items})
}

func (h *Handler) bad(w http.ResponseWriter, msg string) {
	h.write(w, http.StatusBadRequest, map[string]string{"error": msg})
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, repo.ErrNotFound) {
		h.write(w, http.StatusNotFound, map[string]string{"error": "не найдено"})
		return
	}
	h.log.Error("api: request failed", slog.String("err", err.Error()))
	h.write(w, http.StatusInternalServerError, map[string]string{"error": "внутренняя ошибка"})
}

func (h *Handler) write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.log.Warn("api: write response", slog.String("err", err.Error()))
	}
}
