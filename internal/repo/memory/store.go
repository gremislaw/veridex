// Package memory - эталонная реализация ChainStore в памяти. Служит моделью в
// property-based тестах синхронизатора и образцом поведения для контрактных
// тестов: PostgreSQL-реализация обязана вести себя так же
package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo"
)

type Store struct {
	mu sync.Mutex

	inited     bool
	chainID    uint64
	filterHash string

	// blocks[i] лежит на высоте anchor+i: хранится только непрерывная цепочка
	anchor uint64
	blocks []entity.Block

	safe, finalized *entity.BlockRef
	sourceHeads     entity.HeadNumbers
	halted          string
	updatedAt       time.Time

	reorgs []entity.Reorg
	nextID int64

	now func() time.Time
}

func New() *Store {
	return &Store{now: time.Now}
}

func (s *Store) Init(_ context.Context, chainID uint64, filterHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		s.inited, s.chainID, s.filterHash = true, chainID, filterHash
		s.updatedAt = s.now()
		return nil
	}
	if s.chainID != chainID || s.filterHash != filterHash {
		return repo.ErrConfigMismatch
	}
	return nil
}

func (s *Store) State(_ context.Context) (entity.SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return entity.SyncState{}, repo.ErrNotFound
	}
	st := entity.SyncState{
		ChainID:      s.chainID,
		FilterHash:   s.filterHash,
		Safe:         cloneRef(s.safe),
		Finalized:    cloneRef(s.finalized),
		SourceHeads:  s.sourceHeads,
		HaltedReason: s.halted,
		UpdatedAt:    s.updatedAt,
	}
	if len(s.blocks) > 0 {
		anchor := s.anchor
		tip := s.blocks[len(s.blocks)-1].Ref()
		st.Anchor, st.Tip = &anchor, &tip
	}
	return st, nil
}

func (s *Store) HeaderAt(_ context.Context, n uint64) (entity.Header, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.at(n)
	if !s.inited || !ok {
		return entity.Header{}, repo.ErrNotFound
	}
	return b.Header, nil
}

func (s *Store) Block(_ context.Context, n uint64) (entity.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.at(n)
	if !s.inited || !ok {
		return entity.Block{}, repo.ErrNotFound
	}
	return cloneBlock(b), nil
}

func (s *Store) Headers(_ context.Context, from, to uint64) ([]entity.Header, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return nil, repo.ErrNotFound
	}
	var out []entity.Header
	for n := from; n <= to; n++ {
		if b, ok := s.at(n); ok {
			out = append(out, b.Header)
		}
		if n == ^uint64(0) {
			break
		}
	}
	return out, nil
}

func (s *Store) Append(_ context.Context, blocks []entity.Block) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return repo.ErrNotFound
	}
	if len(blocks) == 0 {
		return nil
	}
	if len(s.blocks) > 0 {
		tip := s.blocks[len(s.blocks)-1]
		if blocks[0].Number != tip.Number+1 || blocks[0].ParentHash != tip.Hash {
			return repo.ErrTipMismatch
		}
	}
	for i := range blocks {
		if i > 0 && (blocks[i].Number != blocks[i-1].Number+1 || blocks[i].ParentHash != blocks[i-1].Hash) {
			return repo.ErrNotLinked
		}
		if err := checkLogs(blocks[i]); err != nil {
			return err
		}
	}

	if len(s.blocks) == 0 {
		s.anchor = blocks[0].Number
	}
	for _, b := range blocks {
		b = cloneBlock(b)
		b.Finality = entity.FinalityUnsafe
		slices.SortFunc(b.Logs, func(x, y entity.Log) int { return int(x.LogIndex) - int(y.LogIndex) })
		s.blocks = append(s.blocks, b)
	}
	s.updatedAt = s.now()
	return nil
}

func (s *Store) Rollback(_ context.Context, r entity.Reorg) (entity.Reorg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return entity.Reorg{}, repo.ErrNotFound
	}
	if len(s.blocks) == 0 {
		return entity.Reorg{}, repo.ErrTipMismatch
	}
	tip := s.blocks[len(s.blocks)-1].Ref()
	if r.OldTip != tip || r.Ancestor.Number >= tip.Number {
		return entity.Reorg{}, repo.ErrTipMismatch
	}

	// keep - сколько блоков остаётся; ниже якоря остаётся ноль
	keep := 0
	if r.Ancestor.Number >= s.anchor {
		keep = int(r.Ancestor.Number-s.anchor) + 1
		if s.blocks[keep-1].Hash != r.Ancestor.Hash {
			return entity.Reorg{}, repo.ErrAncestorMismatch
		}
	}
	for _, b := range s.blocks[keep:] {
		if b.Finality == entity.FinalityFinalized {
			return entity.Reorg{}, repo.ErrFinalizedRollback
		}
	}

	r.Orphaned = nil
	r.LogsRemoved = 0
	for _, b := range s.blocks[keep:] {
		r.Orphaned = append(r.Orphaned, b.Hash)
		r.LogsRemoved += int64(len(b.Logs))
	}
	r.Depth = tip.Number - r.Ancestor.Number
	if r.DetectedAt.IsZero() {
		r.DetectedAt = s.now()
	}
	s.nextID++
	r.ID = s.nextID

	s.blocks = s.blocks[:keep]
	if s.safe != nil && s.safe.Number > r.Ancestor.Number {
		s.safe = nil
		if keep > 0 {
			ref := s.blocks[keep-1].Ref()
			s.safe = &ref
		}
	}
	s.reorgs = append(s.reorgs, cloneReorg(r))
	s.updatedAt = s.now()
	return cloneReorg(r), nil
}

func (s *Store) MarkFinality(_ context.Context, f entity.Finality, ref entity.BlockRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return repo.ErrNotFound
	}
	if f != entity.FinalitySafe && f != entity.FinalityFinalized {
		return repo.ErrInvalidBlock
	}
	b, ok := s.at(ref.Number)
	if !ok {
		return repo.ErrNotFound
	}
	if b.Hash != ref.Hash {
		return repo.ErrFinalityConflict
	}

	for i := range s.blocks {
		if s.blocks[i].Number > ref.Number {
			break
		}
		s.blocks[i].Finality = max(s.blocks[i].Finality, f)
	}
	// финализированное всегда и безопасно
	s.safe = maxRef(s.safe, ref)
	if f == entity.FinalityFinalized {
		s.finalized = maxRef(s.finalized, ref)
	}
	s.updatedAt = s.now()
	return nil
}

func (s *Store) SaveHeads(_ context.Context, h entity.HeadNumbers) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return repo.ErrNotFound
	}
	s.sourceHeads = h
	s.updatedAt = s.now()
	return nil
}

func (s *Store) Halt(_ context.Context, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return repo.ErrNotFound
	}
	s.halted = reason
	s.updatedAt = s.now()
	return nil
}

func (s *Store) Reorgs(_ context.Context, limit int) ([]entity.Reorg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inited {
		return nil, repo.ErrNotFound
	}
	var out []entity.Reorg
	for i := len(s.reorgs) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, cloneReorg(s.reorgs[i]))
	}
	return out, nil
}

// Blocks - все сохранённые блоки с логами. Нужен тестам для сверки с моделью
func (s *Store) Blocks() []entity.Block {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]entity.Block, len(s.blocks))
	for i, b := range s.blocks {
		out[i] = cloneBlock(b)
	}
	return out
}

func (s *Store) at(n uint64) (entity.Block, bool) {
	if len(s.blocks) == 0 || n < s.anchor || n-s.anchor >= uint64(len(s.blocks)) {
		return entity.Block{}, false
	}
	return s.blocks[n-s.anchor], true
}

// checkLogs - то же, что в PostgreSQL обеспечивают PK и FK таблицы logs
func checkLogs(b entity.Block) error {
	seen := make(map[uint]struct{}, len(b.Logs))
	for _, l := range b.Logs {
		if l.BlockNumber != b.Number || l.BlockHash != b.Hash {
			return repo.ErrInvalidBlock
		}
		if _, dup := seen[l.LogIndex]; dup {
			return repo.ErrInvalidBlock
		}
		seen[l.LogIndex] = struct{}{}
	}
	return nil
}

func maxRef(cur *entity.BlockRef, ref entity.BlockRef) *entity.BlockRef {
	if cur != nil && cur.Number >= ref.Number {
		return cur
	}
	return &ref
}

func cloneRef(r *entity.BlockRef) *entity.BlockRef {
	if r == nil {
		return nil
	}
	c := *r
	return &c
}

func cloneBlock(b entity.Block) entity.Block {
	b.Logs = slices.Clone(b.Logs)
	for i := range b.Logs {
		b.Logs[i].Topics = slices.Clone(b.Logs[i].Topics)
		b.Logs[i].Data = slices.Clone(b.Logs[i].Data)
	}
	return b
}

func cloneReorg(r entity.Reorg) entity.Reorg {
	r.Orphaned = slices.Clone(r.Orphaned)
	if r.Orphaned == nil {
		r.Orphaned = []common.Hash{}
	}
	return r
}
