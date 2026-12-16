// Package rpc - JSON-RPC клиент по HTTP: батчи, ретраи с экспоненциальной
// задержкой и джиттером, ограничение частоты запросов
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Hooks - необязательные хуки для метрик. Вызываются синхронно
type Hooks struct {
	// OnRequest - после каждой HTTP-попытки. method == "batch" для батча
	OnRequest func(method string, d time.Duration, err error)
	// OnRetry - перед ожиданием очередной попытки
	OnRetry func(method string, attempt int, delay time.Duration, err error)
}

type Config struct {
	URL string
	// Timeout - на одну HTTP-попытку
	Timeout time.Duration
	// BatchLimit - максимум запросов в одном HTTP-батче
	BatchLimit int
	// RateLimit - HTTP-запросов в секунду, 0 - без ограничения
	RateLimit float64
	// MaxRetries - число повторов после первой попытки, 0 - без повторов
	MaxRetries int
	RetryBase  time.Duration
	RetryMax   time.Duration

	HTTPClient *http.Client
	Hooks      Hooks
	// Sleep подменяется в тестах; по умолчанию ждёт таймер или отмену контекста
	Sleep func(ctx context.Context, d time.Duration) error
}

type Client struct {
	cfg     Config
	http    *http.Client
	limiter *limiter
	nextID  atomic.Uint64
}

func New(cfg Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, errors.New("rpc: empty URL")
	}
	if cfg.MaxRetries < 0 {
		return nil, errors.New("rpc: negative MaxRetries")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.BatchLimit <= 0 {
		cfg.BatchLimit = 50
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 250 * time.Millisecond
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 30 * time.Second
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleep
	}
	c := &Client{cfg: cfg, http: cfg.HTTPClient}
	if c.http == nil {
		c.http = &http.Client{}
	}
	if cfg.RateLimit > 0 {
		c.limiter = &limiter{interval: time.Duration(float64(time.Second) / cfg.RateLimit)}
	}
	return c, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// limiter выдаёт слоты через равные интервалы
type limiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (l *limiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	at := l.next
	if at.Before(now) {
		at = now
	}
	l.next = at.Add(l.interval)
	l.mu.Unlock()
	if d := at.Sub(now); d > 0 {
		return sleep(ctx, d)
	}
	return nil
}

// Call - один запрос. result может быть nil. JSON null в ответе обнуляет
// result, если это указатель на указатель, и не трогает остальные типы
func (c *Client) Call(ctx context.Context, result any, method string, params ...any) error {
	calls := []Call{{Method: method, Params: params, Result: result}}
	body, err := c.encode(calls, false)
	if err != nil {
		return err
	}
	var resp response
	_, err = c.do(ctx, method, body, func(raw []byte) error {
		resp = response{}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return &Error{Class: ClassClient, Err: fmt.Errorf("decode response: %w", err)}
		}
		if resp.Error != nil && resp.Error.Code == codeLimitExceeded {
			return &Error{Class: ClassRateLimited, Err: resp.Error}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return resp.fill(&calls[0])
}

// Call - элемент батча. После BatchCall заполнен Error или Result
type Call struct {
	Method string
	Params []any
	Result any
	// Error - ошибка этого элемента (*RPCError, ErrNoResponse или ошибка декодирования)
	Error error

	id uint64
}

// BatchCall выполняет запросы батчами по BatchLimit. Возвращённая ошибка -
// сбой транспорта целиком; ошибки отдельных элементов лежат в calls[i].Error
func (c *Client) BatchCall(ctx context.Context, calls []Call) error {
	for start := 0; start < len(calls); start += c.cfg.BatchLimit {
		end := min(start+c.cfg.BatchLimit, len(calls))
		if err := c.batch(ctx, calls[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) batch(ctx context.Context, calls []Call) error {
	body, err := c.encode(calls, true)
	if err != nil {
		return err
	}
	var items []response
	_, err = c.do(ctx, "batch", body, func(raw []byte) error {
		items = nil
		return decodeBatch(raw, &items)
	})
	if err != nil {
		return err
	}
	byID := make(map[uint64]*response, len(items))
	for i := range items {
		byID[items[i].ID] = &items[i]
	}
	for i := range calls {
		r, ok := byID[calls[i].id]
		if !ok {
			calls[i].Error = ErrNoResponse
			continue
		}
		calls[i].Error = r.fill(&calls[i])
	}
	return nil
}

func decodeBatch(raw []byte, out *[]response) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		// провайдер отверг батч целиком и ответил одним объектом
		var r response
		if err := json.Unmarshal(raw, &r); err == nil && r.Error != nil {
			if r.Error.Code == codeLimitExceeded {
				return &Error{Class: ClassRateLimited, Err: r.Error}
			}
			return &Error{Class: ClassClient, Err: r.Error}
		}
		return &Error{Class: ClassClient, Err: errors.New("batch response is not an array")}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{Class: ClassClient, Err: fmt.Errorf("decode batch response: %w", err)}
	}
	for _, r := range *out {
		if r.Error != nil && r.Error.Code == codeLimitExceeded {
			return &Error{Class: ClassRateLimited, Err: r.Error}
		}
	}
	return nil
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type response struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

func (r *response) fill(c *Call) error {
	if r.Error != nil {
		return r.Error
	}
	if c.Result == nil {
		return nil
	}
	if err := json.Unmarshal(r.Result, c.Result); err != nil {
		return fmt.Errorf("decode %s result: %w", c.Method, err)
	}
	return nil
}

func (c *Client) encode(calls []Call, asArray bool) ([]byte, error) {
	reqs := make([]request, len(calls))
	for i := range calls {
		calls[i].id = c.nextID.Add(1)
		p := calls[i].Params
		if p == nil {
			p = []any{}
		}
		reqs[i] = request{JSONRPC: "2.0", ID: calls[i].id, Method: calls[i].Method, Params: p}
	}
	var v any = reqs
	if !asArray {
		v = reqs[0]
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("rpc: encode request: %w", err)
	}
	return b, nil
}

// do выполняет HTTP-запрос с ретраями. validate разбирает тело и может вернуть
// *Error, чтобы ответ с HTTP 200, но «ограничением частоты» тоже повторялся
func (c *Client) do(ctx context.Context, method string, body []byte, validate func([]byte) error) ([]byte, error) {
	var lastErr error
	for attempt := 0; ; attempt++ {
		raw, err := c.attempt(ctx, method, body)
		if err == nil {
			err = validate(raw)
		}
		if err == nil {
			return raw, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		var re *Error
		if !errors.As(err, &re) || !re.Class.Retryable() || attempt >= c.cfg.MaxRetries {
			if attempt > 0 {
				return nil, fmt.Errorf("after %d attempts: %w", attempt+1, lastErr)
			}
			return nil, lastErr
		}
		delay := c.backoff(attempt, re.RetryAfter)
		if h := c.cfg.Hooks.OnRetry; h != nil {
			h(method, attempt+1, delay, err)
		}
		if err := c.cfg.Sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

// backoff - «полный» джиттер в верхней половине интервала base*2^attempt;
// Retry-After сервера имеет приоритет, но не больше RetryMax
func (c *Client) backoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, c.cfg.RetryMax)
	}
	d := c.cfg.RetryMax
	if attempt < 32 {
		d = min(c.cfg.RetryBase<<attempt, c.cfg.RetryMax)
	}
	if d <= 1 {
		return d
	}
	half := d / 2
	return half + time.Duration(rand.Int64N(int64(d-half)+1))
}

func (c *Client) attempt(ctx context.Context, method string, body []byte) (raw []byte, err error) {
	start := time.Now()
	defer func() {
		if h := c.cfg.Hooks.OnRequest; h != nil {
			h(method, time.Since(start), err)
		}
	}()
	if c.limiter != nil {
		if err := c.limiter.wait(ctx); err != nil {
			return nil, err
		}
	}
	actx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(actx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Class: ClassClient, Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.transportErr(ctx, actx, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, c.transportErr(ctx, actx, err)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &Error{Class: ClassRateLimited, Status: resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")), Err: errors.New(snippet(data))}
	case resp.StatusCode >= 500:
		return nil, &Error{Class: ClassServer, Status: resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")), Err: errors.New(snippet(data))}
	case resp.StatusCode != http.StatusOK:
		return nil, &Error{Class: ClassClient, Status: resp.StatusCode, Err: errors.New(snippet(data))}
	}
	return data, nil
}

func (c *Client) transportErr(parent, attempt context.Context, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if attempt.Err() != nil {
		return &Error{Class: ClassTimeout, Err: err}
	}
	return &Error{Class: ClassNetwork, Err: err}
}

func parseRetryAfter(v string) time.Duration {
	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 0
}

func snippet(b []byte) string {
	const max = 200
	if len(b) > max {
		b = b[:max]
	}
	return string(bytes.TrimSpace(b))
}
