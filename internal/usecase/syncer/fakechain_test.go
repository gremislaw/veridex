package syncer_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo/storetest"
)

// fakeChain - модель сети для тестов синхронизатора: дерево блоков, каноническая
// ветка, монотонные safe/finalized и история прежних состояний, из которой
// «отстающая реплика» отвечает на часть запросов
type fakeChain struct {
	mu sync.Mutex

	chainID uint64
	blocks  map[common.Hash]entity.Block
	cur     view
	history []view
	branch  uint64

	safeDepth, finDepth uint64
	noTags              bool

	// lagProb - доля запросов, которые обслуживает случайное прежнее состояние
	lagProb float64
	rng     *rand.Rand

	// errNext - сколько следующих запросов вернут ошибку сети
	errNext int
}

type view struct {
	canon     []common.Hash // canon[n] - хеш блока на высоте n
	safe, fin uint64
}

var errNetwork = errors.New("network error")

func newFakeChain(length int, safeDepth, finDepth uint64) *fakeChain {
	c := &fakeChain{
		chainID:   1337,
		blocks:    map[common.Hash]entity.Block{},
		safeDepth: safeDepth,
		finDepth:  finDepth,
		rng:       rand.New(rand.NewPCG(1, 2)),
	}
	genesis := storetest.NewBlock(0, common.Hash{}, 0)
	c.blocks[genesis.Hash] = genesis
	c.cur.canon = []common.Hash{genesis.Hash}
	c.extend(length - 1)
	return c
}

func (c *fakeChain) head() uint64 { return uint64(len(c.cur.canon) - 1) }

func (c *fakeChain) block(n uint64) entity.Block {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocks[c.cur.canon[n]]
}

// extend дописывает k блоков к канонической ветке
func (c *fakeChain) extend(k int) {
	c.snapshot()
	for i := 0; i < k; i++ {
		parent := c.blocks[c.cur.canon[len(c.cur.canon)-1]]
		b := storetest.NewBlock(parent.Number+1, parent.Hash, c.branch)
		c.blocks[b.Hash] = b
		c.cur.canon = append(c.cur.canon, b.Hash)
	}
	c.updateTags()
}

// reorg отрезает depth блоков и строит новую ветку длиной length. Финализированный
// блок не трогается - вызывающий обязан проверить canReorg
func (c *fakeChain) reorg(depth uint64, length int) {
	c.snapshot()
	c.branch++
	c.cur.canon = c.cur.canon[:uint64(len(c.cur.canon))-depth]
	for i := 0; i < length; i++ {
		parent := c.blocks[c.cur.canon[len(c.cur.canon)-1]]
		b := storetest.NewBlock(parent.Number+1, parent.Hash, c.branch)
		c.blocks[b.Hash] = b
		c.cur.canon = append(c.cur.canon, b.Hash)
	}
	c.cur.safe = min(c.cur.safe, c.head())
	c.updateTags()
}

// maxReorgDepth - самая глубокая реорганизация, не задевающая финализированный блок
func (c *fakeChain) maxReorgDepth() uint64 { return c.head() - c.cur.fin }

// forceReorg - нарушение финальности (сбой консенсуса или лживая нода)
func (c *fakeChain) forceReorg(depth uint64, length int) {
	fin := c.cur.fin
	c.reorg(depth, length)
	c.cur.fin = min(fin, c.head())
}

func (c *fakeChain) updateTags() {
	h := c.head()
	if h >= c.safeDepth {
		c.cur.safe = max(c.cur.safe, h-c.safeDepth)
	}
	if h >= c.finDepth {
		c.cur.fin = max(c.cur.fin, h-c.finDepth)
	}
	c.cur.safe = max(c.cur.safe, c.cur.fin)
}

func (c *fakeChain) snapshot() {
	v := view{canon: slices.Clone(c.cur.canon), safe: c.cur.safe, fin: c.cur.fin}
	c.history = append(c.history, v)
	if len(c.history) > 30 {
		c.history = c.history[1:]
	}
}

func (c *fakeChain) pick() (view, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.errNext > 0 {
		c.errNext--
		return view{}, errNetwork
	}
	if c.lagProb > 0 && len(c.history) > 0 && c.rng.Float64() < c.lagProb {
		return c.history[c.rng.IntN(len(c.history))], nil
	}
	return c.cur, nil
}

func (c *fakeChain) header(h common.Hash) entity.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocks[h].Header
}

func (c *fakeChain) ChainID(context.Context) (uint64, error) { return c.chainID, nil }

func (c *fakeChain) Heads(context.Context) (entity.Heads, error) {
	v, err := c.pick()
	if err != nil {
		return entity.Heads{}, err
	}
	h := entity.Heads{Latest: c.header(v.canon[len(v.canon)-1])}
	if !c.noTags {
		safe, fin := c.header(v.canon[v.safe]), c.header(v.canon[v.fin])
		h.Safe, h.Finalized = &safe, &fin
	}
	return h, nil
}

func (c *fakeChain) Headers(_ context.Context, from, to uint64) ([]entity.Header, error) {
	v, err := c.pick()
	if err != nil {
		return nil, err
	}
	var out []entity.Header
	for n := from; n <= to && n < uint64(len(v.canon)); n++ {
		out = append(out, c.header(v.canon[n]))
	}
	return out, nil
}

func (c *fakeChain) Blocks(_ context.Context, from, to uint64) ([]entity.Block, error) {
	v, err := c.pick()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []entity.Block
	for n := from; n <= to && n < uint64(len(v.canon)); n++ {
		out = append(out, c.blocks[v.canon[n]])
	}
	return out, nil
}
