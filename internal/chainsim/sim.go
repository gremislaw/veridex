// Package chainsim - детерминированный эмулятор EVM-сети. Строит настоящие
// go-ethereum заголовки, транзакции и квитанции с корректными корнями и bloom,
// умеет реорганизации, отстающую реплику, подмену данных и сбои.
package chainsim

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
)

var (
	// ErrBelowFinalized - реорганизация затронула бы финализированный блок
	ErrBelowFinalized = errors.New("chainsim: reorg below finalized block")
	// ErrBadReorg - глубина больше высоты цепочки
	ErrBadReorg = errors.New("chainsim: reorg depth exceeds chain height")
)

// Config - параметры сети
type Config struct {
	Seed    uint64
	ChainID uint64
	// InitialBlocks - сколько блоков намайнить после генезиса при создании
	InitialBlocks uint64
	// MaxTxPerBlock >= 2: в каждом блоке от 2 до MaxTxPerBlock транзакций,
	// в каждой от 1 до 3 логов, чтобы подмена логов всегда была наблюдаема
	MaxTxPerBlock int
	BlockTime     uint64
	GenesisTime   uint64
	// FinalityDepth и SafeDepth: finalized = head-FinalityDepth, safe = head-SafeDepth
	FinalityDepth uint64
	SafeDepth     uint64
	// NoFinality - сеть без тегов safe/finalized (угловой случай C13)
	NoFinality bool
}

// DefaultConfig - значения по умолчанию для локального запуска и тестов
func DefaultConfig() Config {
	return Config{
		ChainID:       31337,
		InitialBlocks: 64,
		MaxTxPerBlock: 6,
		BlockTime:     12,
		GenesisTime:   1_700_000_000,
		FinalityDepth: 32,
		SafeDepth:     8,
	}
}

func (c Config) validate() error {
	switch {
	case c.MaxTxPerBlock < 2:
		return errors.New("chainsim: MaxTxPerBlock must be >= 2")
	case c.SafeDepth > c.FinalityDepth:
		return errors.New("chainsim: SafeDepth must be <= FinalityDepth")
	case c.BlockTime == 0:
		return errors.New("chainsim: BlockTime must be > 0")
	}
	return nil
}

// Block - блок цепочки целиком. Каноничные блоки неизменяемы после создания
type Block struct {
	Header   *types.Header
	Hash     common.Hash
	Txs      types.Transactions
	Receipts types.Receipts
}

// Number - высота блока
func (b *Block) Number() uint64 { return b.Header.Number.Uint64() }

// Sim - эмулируемая сеть. Все методы безопасны для конкурентного использования
type Sim struct {
	mu  sync.RWMutex
	cfg Config
	rng *rand.Rand

	keys   []*ecdsa.PrivateKey
	nonces []uint64
	signer types.Signer
	addrs  []common.Address

	chain  []*Block // каноничная цепочка, индекс = высота
	byHash map[common.Hash]*Block
	// forkSeq попадает в extraData, чтобы блоки альтернативной ветки отличались хешем
	forkSeq   uint64
	safe      uint64
	finalized uint64

	lag     uint64
	stalled bool
	stallAt uint64
	tamper  Tamper

	subs   map[int]chan *types.Header
	nextID int

	fmu   sync.Mutex
	fault Fault

	rpcSrv *rpc.Server
}

// New создаёт сеть с генезисом и InitialBlocks блоками
func New(cfg Config) (*Sim, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	s := &Sim{
		cfg:    cfg,
		rng:    rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
		signer: types.LatestSignerForChainID(new(big.Int).SetUint64(cfg.ChainID)),
		byHash: map[common.Hash]*Block{},
		subs:   map[int]chan *types.Header{},
	}
	for i := 0; i < 8; i++ {
		seed := crypto.Keccak256([]byte(fmt.Sprintf("chainsim-key-%d-%d", cfg.Seed, i)))
		k, err := crypto.ToECDSA(seed)
		if err != nil {
			return nil, fmt.Errorf("New derive key: %w", err)
		}
		s.keys = append(s.keys, k)
		s.addrs = append(s.addrs, crypto.PubkeyToAddress(k.PublicKey))
	}
	s.nonces = make([]uint64, len(s.keys))
	s.appendBlock(s.genesis())
	s.mineLocked(cfg.InitialBlocks)
	return s, nil
}

func (s *Sim) genesis() *Block {
	h := &types.Header{
		Number:      new(big.Int),
		Difficulty:  new(big.Int),
		Time:        s.cfg.GenesisTime,
		GasLimit:    gasLimit,
		BaseFee:     big.NewInt(baseFee),
		UncleHash:   types.EmptyUncleHash,
		TxHash:      types.EmptyRootHash,
		ReceiptHash: types.EmptyRootHash,
		Extra:       []byte("genesis"),
	}
	return &Block{Header: h, Hash: h.Hash(), Receipts: types.Receipts{}}
}

func (s *Sim) appendBlock(b *Block) {
	s.chain = append(s.chain, b)
	s.byHash[b.Hash] = b
}

func (s *Sim) headLocked() uint64 { return uint64(len(s.chain) - 1) }

// Head - высота реальной (не отстающей) головы
func (s *Sim) Head() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.headLocked()
}

// Safe - высота safe-блока реальной цепочки
func (s *Sim) Safe() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.safe
}

// Finalized - высота finalized-блока реальной цепочки
func (s *Sim) Finalized() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.finalized
}

// Block возвращает каноничный блок без подмены (nil, если высоты нет)
func (s *Sim) Block(number uint64) *Block {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if number >= uint64(len(s.chain)) {
		return nil
	}
	return s.chain[number]
}

// BlockByHash ищет блок среди всех, включая осиротевшие
func (s *Sim) BlockByHash(h common.Hash) *Block {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byHash[h]
}

// Mine добавляет n блоков к голове
func (s *Sim) Mine(n uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mineLocked(n)
}

func (s *Sim) mineLocked(n uint64) {
	oldView := s.viewHeadLocked()
	for i := uint64(0); i < n; i++ {
		s.appendBlock(s.buildBlock(s.chain[len(s.chain)-1].Header))
	}
	s.updateFinalityLocked()
	for num := oldView + 1; num <= s.viewHeadLocked(); num++ {
		s.publishLocked(s.chain[num].Header)
	}
}

// Reorg откатывает depth последних блоков и строит вместо них newLen новых.
// Глубже финализированного блока реорганизация запрещена
func (s *Sim) Reorg(depth, newLen uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := s.headLocked()
	if depth > head {
		return ErrBadReorg
	}
	fork := head - depth
	if fork < s.finalized {
		return fmt.Errorf("Reorg depth %d: %w", depth, ErrBelowFinalized)
	}
	s.chain = s.chain[:fork+1]
	s.forkSeq++
	for i := uint64(0); i < newLen; i++ {
		s.appendBlock(s.buildBlock(s.chain[len(s.chain)-1].Header))
	}
	// safe мог указывать на снятый блок: возвращаем его к точке развилки
	if s.safe > fork {
		s.safe = fork
	}
	s.updateFinalityLocked()
	for num := uint64(0); num <= s.viewHeadLocked(); num++ {
		if num > fork {
			s.publishLocked(s.chain[num].Header)
		}
	}
	return nil
}

// updateFinalityLocked двигает safe и finalized только вперёд
func (s *Sim) updateFinalityLocked() {
	head := s.headLocked()
	if head >= s.cfg.FinalityDepth && head-s.cfg.FinalityDepth > s.finalized {
		s.finalized = head - s.cfg.FinalityDepth
	}
	if head >= s.cfg.SafeDepth && head-s.cfg.SafeDepth > s.safe {
		s.safe = head - s.cfg.SafeDepth
	}
	if s.safe < s.finalized {
		s.safe = s.finalized
	}
}

// Lag делает голову, видимую клиентам, на n блоков ниже реальной.
// Lag(0) возвращает нормальный режим
func (s *Sim) Lag(n uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lag = n
}

// Stall замораживает видимую голову на текущей высоте (on) или снимает заморозку
func (s *Sim) Stall(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on && !s.stalled {
		s.stallAt = s.viewHeadLocked()
	}
	s.stalled = on
}

// viewHeadLocked - голова с точки зрения клиента отстающей реплики
func (s *Sim) viewHeadLocked() uint64 {
	head := s.headLocked()
	v := head
	if s.lag >= head {
		v = 0
	} else {
		v = head - s.lag
	}
	if s.stalled && s.stallAt < v {
		v = s.stallAt
	}
	return v
}

// Heads возвращает latest/safe/finalized так, как их видит клиент
func (s *Sim) Heads() (latest, safe, finalized uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v := s.viewHeadLocked()
	return v, min(s.safe, v), min(s.finalized, v)
}

func (s *Sim) subscribe() (<-chan *types.Header, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	ch := make(chan *types.Header, 256)
	s.subs[id] = ch
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

func (s *Sim) publishLocked(h *types.Header) {
	for _, ch := range s.subs {
		select {
		case ch <- h:
		default: // медленный подписчик теряет уведомления, как и у настоящей ноды
		}
	}
}
