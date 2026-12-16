package reorgwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Head - ответ провайдера на один опрос
type Head struct {
	Latest Block
	// Finalized - nil, если сеть/провайдер не поддерживает тег finalized
	Finalized *Block
}

// Provider - минимальный интерфейс источника заголовков
type Provider interface {
	// Head возвращает latest и (если есть) finalized
	Head(ctx context.Context) (Head, error)
	// BlockByHash возвращает заголовок по хешу
	BlockByHash(ctx context.Context, hash string) (Block, error)
}

// ErrNotFound - провайдер не знает блок (например, он уже снят с цепочки)
var ErrNotFound = errors.New("reorgwatch: блок не найден")

// HTTPProvider - JSON-RPC поверх HTTP: eth_getBlockByNumber и eth_getBlockByHash.
// Сетевые ошибки, 429 и 5xx повторяются с экспоненциальной паузой
type HTTPProvider struct {
	endpoint   string
	client     *http.Client
	maxRetries int
	retryBase  time.Duration
	id         atomic.Uint64
}

func NewHTTPProvider(u string, timeout time.Duration, maxRetries int, retryBase time.Duration) *HTTPProvider {
	return &HTTPProvider{endpoint: u, client: &http.Client{Timeout: timeout}, maxRetries: maxRetries, retryBase: retryBase}
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type rpcHeader struct {
	Number     string `json:"number"`
	Hash       string `json:"hash"`
	ParentHash string `json:"parentHash"`
}

func (p *HTTPProvider) Head(ctx context.Context) (Head, error) {
	latest, err := p.block(ctx, "eth_getBlockByNumber", "latest")
	if err != nil {
		return Head{}, err
	}
	h := Head{Latest: latest}
	// finalized может не поддерживаться: это не отказ провайдера
	if fin, err := p.block(ctx, "eth_getBlockByNumber", "finalized"); err == nil {
		h.Finalized = &fin
	} else if ctx.Err() != nil {
		return Head{}, ctx.Err()
	}
	return h, nil
}

func (p *HTTPProvider) BlockByHash(ctx context.Context, hash string) (Block, error) {
	return p.block(ctx, "eth_getBlockByHash", hash)
}

func (p *HTTPProvider) block(ctx context.Context, method, arg string) (Block, error) {
	raw, err := p.call(ctx, method, []any{arg, false})
	if err != nil {
		return Block{}, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return Block{}, ErrNotFound
	}
	var h rpcHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		return Block{}, fmt.Errorf("block decode: %w", err)
	}
	return parseHeader(h)
}

func parseHeader(h rpcHeader) (Block, error) {
	n, err := strconv.ParseUint(strings.TrimPrefix(h.Number, "0x"), 16, 64)
	if err != nil || h.Hash == "" || h.ParentHash == "" {
		return Block{}, fmt.Errorf("parseHeader: некорректный заголовок %q", h.Number)
	}
	return Block{Number: n, Hash: strings.ToLower(h.Hash), Parent: strings.ToLower(h.ParentHash)}, nil
}

func (p *HTTPProvider) call(ctx context.Context, method string, params []any) (json.RawMessage, error) {
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: p.id.Add(1), Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 0; attempt <= p.maxRetries; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(p.retryBase << (attempt - 1))
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
		raw, retry, err := p.do(ctx, body)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			break
		}
	}
	return nil, fmt.Errorf("call %s: %w", method, lastErr)
}

// do - одна попытка; retry сообщает, имеет ли смысл повторять
func (p *HTTPProvider) do(ctx context.Context, body []byte) (json.RawMessage, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		// url в тексте ошибки может содержать ключ API
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, true, fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, true, fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("status %d", resp.StatusCode)
	}
	var r rpcResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, true, fmt.Errorf("decode: %w", err)
	}
	if r.Error != nil {
		return nil, false, fmt.Errorf("rpc error %d: %s", r.Error.Code, r.Error.Message)
	}
	return r.Result, false, nil
}
