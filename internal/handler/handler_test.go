package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/repo"
	"github.com/gremislaw/veridex/internal/repo/memory"
)

type fakeLogs struct{ got repo.LogQuery }

func (f *fakeLogs) Logs(_ context.Context, q repo.LogQuery) ([]entity.Log, error) {
	f.got = q
	// на одну запись больше лимита: признак следующей страницы
	out := make([]entity.Log, q.Limit+1)
	for i := range out {
		out[i] = entity.Log{BlockNumber: 5, LogIndex: uint(i), Address: common.HexToAddress("0x01"), Data: []byte{1}}
	}
	return out, nil
}

func newTestHandler(t *testing.T) (http.Handler, *fakeLogs) {
	t.Helper()
	st := memory.New()
	ctx := context.Background()
	require.NoError(t, st.Init(ctx, 1337, "f"))
	b0 := entity.Block{Header: entity.Header{Number: 5, Hash: common.HexToHash("0x05"), ParentHash: common.HexToHash("0x04")}}
	require.NoError(t, st.Append(ctx, []entity.Block{b0}))
	fl := &fakeLogs{}
	h := New(st, fl, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return h.Router(), fl
}

func get(t *testing.T, h http.Handler, url string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return rec.Code, body
}

func TestStatus_HasAsOf(t *testing.T) {
	h, _ := newTestHandler(t)
	code, body := get(t, h, "/v1/status")
	require.Equal(t, http.StatusOK, code)
	require.EqualValues(t, 1337, body["chain_id"])
	tip := body["as_of"].(map[string]any)["tip"].(map[string]any)
	require.EqualValues(t, 5, tip["number"])
}

func TestBlock(t *testing.T) {
	h, _ := newTestHandler(t)
	code, body := get(t, h, "/v1/blocks/5")
	require.Equal(t, http.StatusOK, code)
	require.EqualValues(t, 5, body["block"].(map[string]any)["number"])
	require.Contains(t, body, "as_of")

	code, _ = get(t, h, "/v1/blocks/99")
	require.Equal(t, http.StatusNotFound, code)
	code, _ = get(t, h, "/v1/blocks/abc")
	require.Equal(t, http.StatusBadRequest, code)
}

func TestLogs_ParamsAndPagination(t *testing.T) {
	h, fl := newTestHandler(t)
	code, body := get(t, h, "/v1/logs?address=0x0000000000000000000000000000000000000001&from_block=3&limit=2&finality=safe")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, uint64(3), fl.got.FromBlock)
	require.Equal(t, 2, fl.got.Limit)
	require.Equal(t, entity.FinalitySafe, fl.got.MinFinality)
	require.NotNil(t, fl.got.Address)
	require.Len(t, body["logs"], 2)

	next, _ := body["next_cursor"].(string)
	require.NotEmpty(t, next)
	c, err := decodeCursor(next)
	require.NoError(t, err)
	require.Equal(t, repo.LogCursor{BlockNumber: 5, LogIndex: 1}, c)

	// курсор уходит в запрос следующей страницы
	_, _ = get(t, h, "/v1/logs?limit=2&cursor="+next)
	require.NotNil(t, fl.got.After)
	require.Equal(t, uint(1), fl.got.After.LogIndex)
}

func TestLogs_BadParams(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, u := range []string{
		"/v1/logs?address=zzz",
		"/v1/logs?topic0=0x12",
		"/v1/logs?from_block=10&to_block=5",
		"/v1/logs?limit=0",
		"/v1/logs?finality=maybe",
		"/v1/logs?cursor=!!!",
	} {
		code, _ := get(t, h, u)
		require.Equal(t, http.StatusBadRequest, code, u)
	}
}

func TestReorgs(t *testing.T) {
	h, _ := newTestHandler(t)
	code, body := get(t, h, "/v1/reorgs")
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, body["reorgs"])
}
