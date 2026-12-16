// Package reorgwatch - наблюдатель реорганизаций сети: независимо опрашивает
// несколько провайдеров, дописывает сырые наблюдения и события реорганизаций
// (данные для RQ3, docs/03-formal-model.md §4).
package reorgwatch

import (
	"errors"
	"fmt"
)

// Block - заголовок блока в объёме, нужном наблюдателю. Хеши - строки в
// нижнем регистре с префиксом 0x, как отдаёт нода
type Block struct {
	Number uint64
	Hash   string
	Parent string
}

// Reorg - реорганизация с точки зрения одного провайдера
type Reorg struct {
	OldHead Block
	NewHead Block
	// LCA - наименьший общий предок старой и новой голов (высшая общая высота)
	LCA Block
	// Depth = OldHead.Number − LCA.Number ≥ 1
	Depth uint64
	// Orphaned - хеши снятых блоков от LCA+1 до OldHead включительно
	Orphaned []string
}

// Kind - исход применения новой головы к известной цепочке
type Kind int

const (
	// KindSame - голова уже в известной цепочке (повтор или отстающий провайдер)
	KindSame Kind = iota
	// KindExtended - новая голова потомок старой, снятых блоков нет
	KindExtended
	// KindReorg - часть известной цепочки снята
	KindReorg
	// KindNeedParent - ветка не стыкуется с известной цепочкой: нужен блок Need
	KindNeedParent
	// KindUnresolved - общий предок глубже окна известной цепочки
	KindUnresolved
)

// Result - итог Apply. Chain - новая известная цепочка (для KindSame и
// ошибочных исходов совпадает со старой)
type Result struct {
	Kind  Kind
	Chain []Block
	Reorg *Reorg
	// Need - хеш и номер недостающего блока для KindNeedParent
	NeedHash   string
	NeedNumber uint64
}

var errBadInput = errors.New("reorgwatch: нарушена связность цепочки или ветки")

// Apply - чистая функция определения реорганизации. chain - известная
// непрерывная цепочка (по возрастанию номеров, каждый блок - родитель
// следующего), branch - непрерывный участок новой цепочки, оканчивающийся
// свежей головой. Реорганизация - это смена канонического хеша на уже виденной
// высоте: тогда LCA находится спуском по ветке до первого блока, который уже
// есть в chain. window ограничивает длину возвращаемой цепочки (0 - без
// ограничения)
func Apply(chain, branch []Block, window int) (Result, error) {
	if len(chain) == 0 || len(branch) == 0 {
		return Result{}, errBadInput
	}
	if err := checkLinked(chain); err != nil {
		return Result{}, err
	}
	if err := checkLinked(branch); err != nil {
		return Result{}, err
	}
	base := chain[0].Number
	old := chain[len(chain)-1]
	head := branch[len(branch)-1]

	at := func(n uint64) (Block, bool) {
		if n < base || n > old.Number {
			return Block{}, false
		}
		return chain[n-base], true
	}

	if b, ok := at(head.Number); ok && b.Hash == head.Hash {
		return Result{Kind: KindSame, Chain: chain}, nil
	}

	var lca Block
	var tail []Block // блоки новой цепочки выше LCA
	found := false
	for i := len(branch) - 1; i >= 0; i-- {
		if b, ok := at(branch[i].Number); ok && b.Hash == branch[i].Hash {
			lca, tail, found = b, branch[i+1:], true
			break
		}
	}
	if !found {
		b0 := branch[0]
		if b0.Number == 0 || b0.Number-1 < base {
			return Result{Kind: KindUnresolved, Chain: chain}, nil
		}
		p, ok := at(b0.Number - 1)
		if !ok || p.Hash != b0.Parent {
			return Result{Kind: KindNeedParent, Chain: chain, NeedHash: b0.Parent, NeedNumber: b0.Number - 1}, nil
		}
		lca, tail = p, branch
	}

	keep := chain[:lca.Number-base+1]
	next := make([]Block, 0, len(keep)+len(tail))
	next = append(next, keep...)
	next = append(next, tail...)
	if window > 0 && len(next) > window {
		next = append([]Block(nil), next[len(next)-window:]...)
	}

	if lca.Number == old.Number {
		return Result{Kind: KindExtended, Chain: next}, nil
	}
	orphaned := make([]string, 0, old.Number-lca.Number)
	for n := lca.Number + 1; n <= old.Number; n++ {
		b, _ := at(n)
		orphaned = append(orphaned, b.Hash)
	}
	return Result{
		Kind:  KindReorg,
		Chain: next,
		Reorg: &Reorg{OldHead: old, NewHead: head, LCA: lca, Depth: old.Number - lca.Number, Orphaned: orphaned},
	}, nil
}

func checkLinked(bs []Block) error {
	for i := 1; i < len(bs); i++ {
		if bs[i].Number != bs[i-1].Number+1 || bs[i].Parent != bs[i-1].Hash {
			return fmt.Errorf("%w: блок %d", errBadInput, bs[i].Number)
		}
	}
	return nil
}

// Fetcher достаёт блок по хешу (подтягивание предков новой головы)
type Fetcher func(hash string) (Block, error)

// ErrBackfillLimit - предков нужно больше, чем разрешено за один тик
var ErrBackfillLimit = errors.New("reorgwatch: превышен предел подтягивания предков")

// Resolve применяет новую голову к цепочке, подтягивая предков через fetch,
// пока ветка не состыкуется. maxBackfill ограничивает число запросов.
// Для KindUnresolved и ошибок возвращается исходная цепочка: вызывающий решает,
// пересоздавать ли наблюдение
func Resolve(chain []Block, head Block, fetch Fetcher, window, maxBackfill int) (Result, error) {
	branch := []Block{head}
	for fetched := 0; ; fetched++ {
		res, err := Apply(chain, branch, window)
		if err != nil || res.Kind != KindNeedParent {
			return res, err
		}
		if fetched >= maxBackfill {
			return Result{}, ErrBackfillLimit
		}
		p, err := fetch(res.NeedHash)
		if err != nil {
			return Result{}, fmt.Errorf("Resolve fetch %s: %w", res.NeedHash, err)
		}
		if p.Hash != res.NeedHash || p.Number != res.NeedNumber || p.Number+1 != branch[0].Number {
			return Result{}, fmt.Errorf("Resolve: провайдер вернул несогласованный блок %d", p.Number)
		}
		branch = append([]Block{p}, branch...)
	}
}

// Seed строит начальную цепочку из головы, подтягивая depth предков
func Seed(head Block, fetch Fetcher, depth int) ([]Block, error) {
	out := []Block{head}
	for i := 0; i < depth && out[0].Number > 0; i++ {
		p, err := fetch(out[0].Parent)
		if err != nil {
			if len(out) > 1 {
				break // неполный посев не мешает: реорганизации глубже посева станут Unresolved
			}
			return nil, fmt.Errorf("Seed fetch: %w", err)
		}
		if p.Hash != out[0].Parent || p.Number+1 != out[0].Number {
			return nil, errBadInput
		}
		out = append([]Block{p}, out...)
	}
	return out, nil
}
