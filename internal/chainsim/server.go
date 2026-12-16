package chainsim

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/rpc"
)

// Handler - HTTP-сервер эмулятора:
//
//	POST /          JSON-RPC (в т.ч. batch), сбои из SetFault применяются здесь
//	GET  /ws        WebSocket JSON-RPC, eth_subscribe("newHeads")
//	POST /admin/... управление: mine?n, reorg?depth&len, lag?n, stall?on, tamper?modes&from, fault?status&hang&count
func (s *Sim) Handler() http.Handler {
	srv := rpc.NewServer()
	if err := srv.RegisterName("eth", &ethAPI{s: s}); err != nil {
		panic("chainsim: register eth api: " + err.Error()) // сигнатуры методов фиксированы
	}
	s.rpcSrv = srv

	mux := http.NewServeMux()
	mux.Handle("/ws", srv.WebsocketHandler([]string{"*"}))
	mux.HandleFunc("/admin/", s.serveAdmin)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if f, ok := s.takeFault(); ok {
			if f.Hang {
				<-r.Context().Done()
				return
			}
			if f.Status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
			}
			http.Error(w, http.StatusText(f.Status), f.Status)
			return
		}
		srv.ServeHTTP(w, r)
	})
	return mux
}

func (s *Sim) serveAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	num := func(k string) uint64 {
		v, _ := strconv.ParseUint(q.Get(k), 10, 64)
		return v
	}
	var err error
	switch strings.TrimPrefix(r.URL.Path, "/admin/") {
	case "mine":
		s.Mine(max(num("n"), 1))
	case "reorg":
		err = s.Reorg(num("depth"), num("len"))
	case "lag":
		s.Lag(num("n"))
	case "stall":
		s.Stall(q.Get("on") != "false")
	case "tamper":
		s.SetTamper(TamperMode(num("modes")), num("from"))
	case "fault":
		count, _ := strconv.Atoi(q.Get("count"))
		status, _ := strconv.Atoi(q.Get("status"))
		s.SetFault(Fault{Status: status, Hang: q.Get("hang") == "true", Count: count})
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	latest, safe, fin := s.Heads()
	fmt.Fprintf(w, "latest=%d safe=%d finalized=%d head=%d\n", latest, safe, fin, s.Head())
}
