package rpc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newTestClient(t *testing.T, h http.HandlerFunc, mut func(*Config)) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var sleeps []time.Duration
	cfg := Config{
		URL: srv.URL, MaxRetries: 3, RetryBase: 100 * time.Millisecond, RetryMax: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil },
	}
	if mut != nil {
		mut(&cfg)
	}
	c, err := New(cfg)
	require.NoError(t, err)
	return c, &sleeps
}

func reply(w http.ResponseWriter, id uint64, result string) {
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(id) + `,"result":` + result + `}`))
}

func itoa(n uint64) string { b, _ := json.Marshal(n); return string(b) }

func TestCall_OK(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "eth_chainId", req.Method)
		reply(w, req.ID, `"0x1"`)
	}, nil)
	var got string
	require.NoError(t, c.Call(context.Background(), &got, "eth_chainId"))
	require.Equal(t, "0x1", got)
}

func TestCall_NullResult(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply(w, req.ID, `null`)
	}, nil)
	v := &struct{}{}
	require.NoError(t, c.Call(context.Background(), &v, "x"))
	require.Nil(t, v)
}

func TestCall_RetriesClasses(t *testing.T) {
	for name, status := range map[string]int{"429": 429, "503": 503} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int32
			var retries int
			c, sleeps := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if n.Add(1) <= 2 {
					w.WriteHeader(status)
					return
				}
				var req request
				_ = json.NewDecoder(r.Body).Decode(&req)
				reply(w, req.ID, `"ok"`)
			}, func(cfg *Config) { cfg.Hooks.OnRetry = func(string, int, time.Duration, error) { retries++ } })
			var got string
			require.NoError(t, c.Call(context.Background(), &got, "x"))
			require.Equal(t, "ok", got)
			require.EqualValues(t, 3, n.Load())
			require.Len(t, *sleeps, 2)
			require.Equal(t, 2, retries)
			// джиттер: [d/2, d], d удваивается
			require.GreaterOrEqual(t, (*sleeps)[0], 50*time.Millisecond)
			require.LessOrEqual(t, (*sleeps)[0], 100*time.Millisecond)
			require.GreaterOrEqual(t, (*sleeps)[1], 100*time.Millisecond)
			require.LessOrEqual(t, (*sleeps)[1], 200*time.Millisecond)
		})
	}
}

func TestCall_RetryAfter(t *testing.T) {
	var n atomic.Int32
	c, sleeps := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
			return
		}
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply(w, req.ID, `1`)
	}, func(cfg *Config) { cfg.RetryMax = 10 * time.Second })
	require.NoError(t, c.Call(context.Background(), nil, "x"))
	require.Equal(t, []time.Duration{7 * time.Second}, *sleeps)
}

func TestCall_NoRetryOn4xxAndRPCError(t *testing.T) {
	var n atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(400)
	}, nil)
	err := c.Call(context.Background(), nil, "x")
	require.ErrorIs(t, err, ErrClient)
	require.EqualValues(t, 1, n.Load())

	n.Store(0)
	c, _ = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"error":{"code":-32601,"message":"nope"}}`))
	}, nil)
	err = c.Call(context.Background(), nil, "x")
	var re *RPCError
	require.ErrorAs(t, err, &re)
	require.Equal(t, -32601, re.Code)
	require.EqualValues(t, 1, n.Load())
}

func TestCall_ZeroRetries(t *testing.T) {
	var n atomic.Int32
	c, sleeps := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(500)
	}, func(cfg *Config) { cfg.MaxRetries = 0 })
	err := c.Call(context.Background(), nil, "x")
	require.ErrorIs(t, err, ErrServer)
	require.EqualValues(t, 1, n.Load())
	require.Empty(t, *sleeps)
}

func TestCall_RetriesExhausted(t *testing.T) {
	var n atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(429)
	}, nil)
	err := c.Call(context.Background(), nil, "x")
	require.ErrorIs(t, err, ErrRateLimited)
	require.Equal(t, ClassRateLimited, ClassOf(err))
	require.EqualValues(t, 4, n.Load())
}

func TestCall_Timeout(t *testing.T) {
	var n atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}, func(cfg *Config) { cfg.Timeout = 30 * time.Millisecond; cfg.MaxRetries = 1 })
	err := c.Call(context.Background(), nil, "x")
	require.ErrorIs(t, err, ErrTimeout)
	require.EqualValues(t, 2, n.Load())
}

func TestCall_ContextCancel(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, c.Call(ctx, nil, "x"), context.Canceled)
}

func TestCall_RateLimitedByRPCCode(t *testing.T) {
	var n atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if n.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"error":{"code":-32005,"message":"limit"}}`))
			return
		}
		reply(w, req.ID, `"ok"`)
	}, nil)
	var got string
	require.NoError(t, c.Call(context.Background(), &got, "x"))
	require.EqualValues(t, 2, n.Load())
}

func TestBatchCall_SplitsAndMatchesByID(t *testing.T) {
	var reqs atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		var in []request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		require.LessOrEqual(t, len(in), 2)
		out := make([]map[string]any, 0, len(in))
		// ответ в обратном порядке; на метод "missing" ответа нет, на "bad" - ошибка
		for i := len(in) - 1; i >= 0; i-- {
			switch in[i].Method {
			case "missing":
			case "bad":
				out = append(out, map[string]any{"id": in[i].ID, "error": map[string]any{"code": -1, "message": "bad"}})
			default:
				out = append(out, map[string]any{"id": in[i].ID, "result": in[i].Params[0]})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}, func(cfg *Config) { cfg.BatchLimit = 2 })

	vals := make([]int, 5)
	calls := make([]Call, 5)
	for i := range calls {
		calls[i] = Call{Method: "echo", Params: []any{i * 10}, Result: &vals[i]}
	}
	calls[1].Method = "bad"
	calls[3].Method = "missing"
	require.NoError(t, c.BatchCall(context.Background(), calls))
	require.EqualValues(t, 3, reqs.Load())
	require.Equal(t, 0, vals[0])
	require.Equal(t, 20, vals[2])
	require.Equal(t, 40, vals[4])
	var re *RPCError
	require.ErrorAs(t, calls[1].Error, &re)
	require.ErrorIs(t, calls[3].Error, ErrNoResponse)
	require.NoError(t, calls[0].Error)
}

func TestBatchCall_RetriesWholeBatch(t *testing.T) {
	var n atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(502)
			return
		}
		var in []request
		_ = json.NewDecoder(r.Body).Decode(&in)
		out := []map[string]any{}
		for _, q := range in {
			out = append(out, map[string]any{"id": q.ID, "result": 1})
		}
		_ = json.NewEncoder(w).Encode(out)
	}, nil)
	calls := []Call{{Method: "a"}, {Method: "b"}}
	require.NoError(t, c.BatchCall(context.Background(), calls))
	require.EqualValues(t, 2, n.Load())
}

func TestRateLimiter_Spacing(t *testing.T) {
	var times []time.Time
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		times = append(times, time.Now())
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply(w, req.ID, `1`)
	}, func(cfg *Config) { cfg.RateLimit = 50 })
	for range 4 {
		require.NoError(t, c.Call(context.Background(), nil, "x"))
	}
	require.GreaterOrEqual(t, times[3].Sub(times[0]), 55*time.Millisecond)
}

func TestHooks_OnRequest(t *testing.T) {
	var methods []string
	var errs int
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply(w, req.ID, `1`)
	}, func(cfg *Config) {
		cfg.Hooks.OnRequest = func(m string, _ time.Duration, err error) {
			methods = append(methods, m)
			if err != nil {
				errs++
			}
		}
	})
	require.NoError(t, c.Call(context.Background(), nil, "eth_chainId"))
	require.Equal(t, []string{"eth_chainId"}, methods)
	require.Zero(t, errs)
}
