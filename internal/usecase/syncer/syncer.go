// Package syncer - ядро индексатора: синхронизация хранилища с канонической
// цепочкой источника, поиск общего предка и откат при реорганизациях, пометка
// финальности. Алгоритм и инварианты I1–I5 описаны в docs/02-architecture.md, §3–4
package syncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo"
	"github.com/dekhovalyg/veridex/internal/usecase"
)

// ErrHalted - индексатор остановлен и ждёт оператора: причина сохранена в
// хранилище (sync_state.halted_reason)
var ErrHalted = errors.New("indexer halted")

type StartMode int

const (
	// StartAt - с блока Start.Number
	StartAt StartMode = iota
	// StartLatest - с latest − Start.Offset
	StartLatest
	// StartFinalized - с последнего финализированного блока
	StartFinalized
)

type Start struct {
	Mode   StartMode
	Number uint64
	Offset uint64
}

type Config struct {
	Start Start
	// BatchSize - сколько блоков забирать за шаг
	BatchSize int
	// FollowDistance - не подходить к голове ближе, чем на столько блоков
	FollowDistance uint64
	// MaxReorgDepth - предел поиска общего предка. Реорганизация глубже него
	// останавливает индексатор, даже если финализированной границы ещё нет
	MaxReorgDepth uint64
	// SuspectThreshold - сколько раз подряд должно повториться «подозрительное»
	// наблюдение (реорганизация глубже границы, противоречие финализированному
	// блоку), прежде чем индексатор остановится или переякорится. Одиночное
	// такое наблюдение почти всегда - устаревшая нода за балансировщиком
	SuspectThreshold int
	// ChainID - ожидаемый chain_id; 0 - принять chain_id источника
	ChainID uint64
	// FilterHash - отпечаток фильтра логов, фиксируется в хранилище
	FilterHash string
}

// Result - итог одного шага
type Result struct {
	Appended int
	Reorg    *entity.Reorg
	// CaughtUp - хранилище догнало цель (голову минус FollowDistance)
	CaughtUp bool
}

// Metrics - наблюдатель за синхронизатором; реализация в internal/metrics
type Metrics interface {
	Heads(h entity.HeadNumbers)
	Appended(blocks, logs int, tip uint64)
	Reorg(r entity.Reorg, took time.Duration)
	Inconsistent(reason string)
	Halted()
}

type Syncer struct {
	src     usecase.BlockSource
	store   repo.ChainStore
	cfg     Config
	log     *slog.Logger
	metrics Metrics
	now     func() time.Time

	// suspects - сколько подозрительных наблюдений подряд; обнуляется любым
	// нормальным шагом. Syncer не потокобезопасен: шаги идут из одного воркера
	suspects int
}

type Deps struct {
	Source  usecase.BlockSource
	Store   repo.ChainStore
	Log     *slog.Logger
	Metrics Metrics
}

func New(d Deps, cfg Config) *Syncer {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 1
	}
	if cfg.SuspectThreshold <= 0 {
		cfg.SuspectThreshold = 3
	}
	m := d.Metrics
	if m == nil {
		m = noopMetrics{}
	}
	return &Syncer{src: d.Source, store: d.Store, cfg: cfg, log: d.Log, metrics: m, now: time.Now}
}

// Prepare сверяет сеть источника с ожиданиями и инициализирует хранилище.
// Вызывается один раз перед первым Step
func (s *Syncer) Prepare(ctx context.Context) error {
	chainID, err := s.src.ChainID(ctx)
	if err != nil {
		return fmt.Errorf("Prepare chain id: %w", err)
	}
	if s.cfg.ChainID != 0 && chainID != s.cfg.ChainID {
		return fmt.Errorf("source chain %d, expected %d: %w", chainID, s.cfg.ChainID, entity.ErrChainIDMismatch)
	}
	if err := s.store.Init(ctx, chainID, s.cfg.FilterHash); err != nil {
		return fmt.Errorf("Prepare init store: %w", err)
	}
	st, err := s.store.State(ctx)
	if err != nil {
		return fmt.Errorf("Prepare state: %w", err)
	}
	if st.HaltedReason != "" {
		return fmt.Errorf("%w: %s", ErrHalted, st.HaltedReason)
	}
	return nil
}

// Step - один шаг синхронизации. Ошибки источника (сеть, неконсистентные
// ответы) возвращаются как есть: шаг можно повторить, данные не тронуты.
// ErrHalted означает, что повторять бессмысленно
func (s *Syncer) Step(ctx context.Context) (Result, error) {
	heads, err := s.src.Heads(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("Step heads: %w", err)
	}
	hn := headNumbers(heads)
	s.metrics.Heads(hn)
	if err := s.store.SaveHeads(ctx, hn); err != nil {
		return Result{}, fmt.Errorf("Step save heads: %w", err)
	}

	st, err := s.store.State(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("Step state: %w", err)
	}
	if st.HaltedReason != "" {
		return Result{}, fmt.Errorf("%w: %s", ErrHalted, st.HaltedReason)
	}
	// Финализированный блок источника ниже уже известного нам: финальность
	// не откатывается, значит, ответила отставшая нода. Её картине не верим
	if heads.Finalized != nil && st.Finalized != nil && heads.Finalized.Number < st.Finalized.Number {
		s.metrics.Inconsistent("stale_heads")
		return Result{}, fmt.Errorf("Step: source finalized %d below stored %d: %w",
			heads.Finalized.Number, st.Finalized.Number, entity.ErrSourceInconsistent)
	}
	if st.Tip == nil {
		return s.anchor(ctx, heads)
	}

	tip := *st.Tip
	target := sub(heads.Latest.Number, s.cfg.FollowDistance)

	// Голова источника ниже нашего tip: либо нода отстаёт, либо цепочка ушла на
	// более короткую ветку. Доказательства расхождения это не даёт - ждём, пока
	// голова дорастёт до tip; тогда короткая ветка обнаружится сверкой хешей
	if heads.Latest.Number < tip.Number {
		return s.idle(ctx, st, heads)
	}

	// Новых блоков для записи нет, но tip мог перестать быть каноническим:
	// реорганизация на ту же высоту. Сверяем хеш на высоте tip
	if target <= tip.Number {
		diverged, err := s.divergedAt(ctx, tip.Number)
		if err != nil {
			return Result{}, err
		}
		if diverged {
			return s.handleReorg(ctx, st)
		}
		return s.idle(ctx, st, heads)
	}

	to := min(tip.Number+uint64(s.cfg.BatchSize), target)
	blocks, err := s.src.Blocks(ctx, tip.Number+1, to)
	if err != nil {
		return Result{}, fmt.Errorf("Step blocks %d-%d: %w", tip.Number+1, to, err)
	}
	if len(blocks) == 0 {
		// источник объявил голову, но блоков не отдаёт: отстающая нода за балансировщиком
		s.metrics.Inconsistent("blocks_missing")
		return Result{}, fmt.Errorf("Step blocks %d-%d: empty: %w", tip.Number+1, to, entity.ErrSourceInconsistent)
	}
	if blocks[0].ParentHash != tip.Hash {
		return s.handleReorg(ctx, st)
	}
	blocks = linkedPrefix(blocks)

	if err := s.store.Append(ctx, blocks); err != nil {
		return Result{}, fmt.Errorf("Step append: %w", err)
	}
	s.suspects = 0
	last := blocks[len(blocks)-1]
	logs := 0
	for _, b := range blocks {
		logs += len(b.Logs)
	}
	s.metrics.Appended(len(blocks), logs, last.Number)

	st.Tip = &entity.BlockRef{Number: last.Number, Hash: last.Hash}
	reorg, err := s.markFinality(ctx, st, heads)
	if err != nil || reorg != nil {
		return Result{Appended: len(blocks), Reorg: reorg}, err
	}
	return Result{Appended: len(blocks), CaughtUp: last.Number >= target}, nil
}

// idle - шаг без новых блоков: только отметки финальности
func (s *Syncer) idle(ctx context.Context, st entity.SyncState, heads entity.Heads) (Result, error) {
	reorg, err := s.markFinality(ctx, st, heads)
	if err != nil || reorg != nil {
		return Result{Reorg: reorg}, err
	}
	s.suspects = 0
	return Result{CaughtUp: true}, nil
}

// anchor записывает первый блок. Стартовый блок - якорь доверия: его хеш не с
// чем сверить, дальше цепочка проверяется связностью от него
func (s *Syncer) anchor(ctx context.Context, heads entity.Heads) (Result, error) {
	n, err := s.startNumber(heads)
	if err != nil {
		return Result{}, err
	}
	blocks, err := s.src.Blocks(ctx, n, n)
	if err != nil {
		return Result{}, fmt.Errorf("anchor block %d: %w", n, err)
	}
	if len(blocks) == 0 {
		s.metrics.Inconsistent("anchor_missing")
		return Result{}, fmt.Errorf("anchor block %d: empty: %w", n, entity.ErrSourceInconsistent)
	}
	if err := s.store.Append(ctx, blocks[:1]); err != nil {
		return Result{}, fmt.Errorf("anchor append: %w", err)
	}
	s.log.Info("syncer: anchored", slog.Uint64("block", n), slog.String("hash", blocks[0].Hash.Hex()))
	s.metrics.Appended(1, len(blocks[0].Logs), n)
	return Result{Appended: 1, CaughtUp: n >= sub(heads.Latest.Number, s.cfg.FollowDistance)}, nil
}

func (s *Syncer) startNumber(heads entity.Heads) (uint64, error) {
	switch s.cfg.Start.Mode {
	case StartAt:
		if s.cfg.Start.Number > heads.Latest.Number {
			return 0, fmt.Errorf("start block %d above latest %d: %w",
				s.cfg.Start.Number, heads.Latest.Number, entity.ErrSourceInconsistent)
		}
		return s.cfg.Start.Number, nil
	case StartLatest:
		return sub(heads.Latest.Number, max(s.cfg.Start.Offset, s.cfg.FollowDistance)), nil
	case StartFinalized:
		if heads.Finalized == nil {
			return 0, errors.New("start from finalized: source has no finalized block")
		}
		return heads.Finalized.Number, nil
	}
	return 0, fmt.Errorf("unknown start mode %d", s.cfg.Start.Mode)
}

// divergedAt - отличается ли канонический хеш на высоте n от сохранённого.
// Высоты вне хранилища (ниже якоря) расхождением не считаются
func (s *Syncer) divergedAt(ctx context.Context, n uint64) (bool, error) {
	stored, err := s.store.HeaderAt(ctx, n)
	if errors.Is(err, repo.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("divergedAt stored %d: %w", n, err)
	}
	canon, err := s.src.Headers(ctx, n, n)
	if err != nil {
		return false, fmt.Errorf("divergedAt canonical %d: %w", n, err)
	}
	if len(canon) == 0 {
		s.metrics.Inconsistent("header_missing")
		return false, fmt.Errorf("divergedAt canonical %d: empty: %w", n, entity.ErrSourceInconsistent)
	}
	return canon[0].Hash != stored.Hash, nil
}

// handleReorg ищет наименьшего общего предка сохранённой и канонической веток
// и откатывает хранилище до него. Откат выполняется только при положительном
// доказательстве: на высоте, которая есть и в хранилище, и у источника, хеши
// различаются. Меньшая голова или несвязный ответ источника к удалению не ведут
func (s *Syncer) handleReorg(ctx context.Context, st entity.SyncState) (Result, error) {
	started := s.now()
	tip, anchor := *st.Tip, *st.Anchor

	low := anchor
	if st.Finalized != nil {
		low = max(low, st.Finalized.Number)
	}
	if s.cfg.MaxReorgDepth > 0 {
		low = max(low, sub(tip.Number, s.cfg.MaxReorgDepth))
	}

	canon, err := s.src.Headers(ctx, low, tip.Number)
	if err != nil {
		return Result{}, fmt.Errorf("handleReorg canonical %d-%d: %w", low, tip.Number, err)
	}
	// откатываемся только по картине, которая дотягивается до нашего tip: короче -
	// отстающая нода или ещё не доросшая короткая ветка, судить по ней рано
	if len(canon) == 0 || canon[len(canon)-1].Number < tip.Number {
		s.metrics.Inconsistent("reorg_view_short")
		return Result{}, fmt.Errorf("handleReorg canonical %d-%d: view too short: %w", low, tip.Number, entity.ErrSourceInconsistent)
	}
	for i := 1; i < len(canon); i++ {
		if canon[i].ParentHash != canon[i-1].Hash || canon[i].Number != canon[i-1].Number+1 {
			s.metrics.Inconsistent("reorg_headers_unlinked")
			return Result{}, fmt.Errorf("handleReorg: canonical headers not linked at %d: %w",
				canon[i].Number, entity.ErrSourceInconsistent)
		}
	}
	stored, err := s.store.Headers(ctx, low, tip.Number)
	if err != nil {
		return Result{}, fmt.Errorf("handleReorg stored: %w", err)
	}

	lca := -1
	for i := int(tip.Number - low); i >= 0; i-- {
		if stored[i].Hash == canon[i].Hash {
			lca = i
			break
		}
	}

	finalizedLow := st.Finalized != nil && st.Finalized.Number == low
	switch {
	case lca == int(tip.Number-low):
		// хеши совпали вплоть до tip: доказательства нет, источник ответил из
		// другого состояния, чем в момент обнаружения
		s.metrics.Inconsistent("reorg_not_confirmed")
		return Result{}, fmt.Errorf("handleReorg: divergence not confirmed at %d: %w", tip.Number, entity.ErrSourceInconsistent)
	case lca < 0 && finalizedLow:
		// источник не согласен с блоком, который уже финализирован
		if !s.suspect("finality_contradiction") {
			return Result{}, fmt.Errorf("handleReorg: source contradicts finalized block %d: %w", low, entity.ErrSourceInconsistent)
		}
		return Result{}, s.halt(ctx, fmt.Sprintf("source contradicts finalized block %d: %v", low, entity.ErrFinalityConflict))
	case lca < 0 && anchor > 0 && low == anchor:
		if !s.suspect("anchor_orphaned") {
			return Result{}, fmt.Errorf("handleReorg: anchor %d orphaned, awaiting confirmation: %w", anchor, entity.ErrSourceInconsistent)
		}
		return s.reanchor(ctx, st, canon[0], started)
	case lca < 0:
		if !s.suspect("deep_reorg") {
			return Result{}, fmt.Errorf("handleReorg: no common ancestor above %d, awaiting confirmation: %w", low, entity.ErrSourceInconsistent)
		}
		return Result{}, s.halt(ctx, fmt.Sprintf(
			"reorg below %d (tip %d, finalized %v): %v", low, tip.Number, refNumber(st.Finalized), entity.ErrDeepReorg))
	}

	ancestor := stored[lca].Ref()
	rec, err := s.store.Rollback(ctx, entity.Reorg{
		DetectedAt: started,
		OldTip:     tip,
		NewTip:     canon[lca+1].Ref(),
		Ancestor:   ancestor,
	})
	if errors.Is(err, repo.ErrFinalizedRollback) {
		return Result{}, s.halt(ctx, fmt.Sprintf("reorg to %d touches finalized blocks", ancestor.Number))
	}
	if err != nil {
		return Result{}, fmt.Errorf("handleReorg rollback: %w", err)
	}

	s.suspects = 0
	took := s.now().Sub(started)
	s.metrics.Reorg(rec, took)
	s.log.Warn("syncer: reorg",
		slog.Uint64("depth", rec.Depth),
		slog.Uint64("ancestor", rec.Ancestor.Number),
		slog.String("old_tip", rec.OldTip.Hash.Hex()),
		slog.String("new_tip", rec.NewTip.Hash.Hex()),
		slog.Int64("logs_removed", rec.LogsRemoved),
		slog.Duration("took", took),
	)
	return Result{Reorg: &rec}, nil
}

// reanchor - реорганизация задела незафинализированный стартовый блок. Общего
// предка в хранилище нет, поэтому хранилище очищается и якорь ставится на
// канонический блок той же высоты. Это две транзакции: при сбое между ними
// хранилище останется пустым, и следующий шаг поставит якорь по конфигу
func (s *Syncer) reanchor(ctx context.Context, st entity.SyncState, canonAnchor entity.Header, started time.Time) (Result, error) {
	anchor := *st.Anchor
	rec, err := s.store.Rollback(ctx, entity.Reorg{
		DetectedAt: started,
		OldTip:     *st.Tip,
		NewTip:     canonAnchor.Ref(),
		Ancestor:   entity.BlockRef{Number: anchor - 1},
	})
	if err != nil {
		return Result{}, fmt.Errorf("reanchor rollback: %w", err)
	}
	s.suspects = 0
	s.metrics.Reorg(rec, s.now().Sub(started))
	s.log.Warn("syncer: anchor orphaned, re-anchoring",
		slog.Uint64("anchor", anchor), slog.Uint64("depth", rec.Depth))

	blocks, err := s.src.Blocks(ctx, anchor, anchor)
	if err != nil || len(blocks) == 0 {
		// следующий шаг увидит пустое хранилище и поставит якорь заново
		return Result{Reorg: &rec}, nil
	}
	if err := s.store.Append(ctx, blocks[:1]); err != nil {
		return Result{Reorg: &rec}, fmt.Errorf("reanchor append: %w", err)
	}
	return Result{Reorg: &rec, Appended: 1}, nil
}

// markFinality помечает сохранённые блоки как safe/finalized. Отметка ставится
// только блоком, который источник сам назвал safe/finalized, и только когда tip
// до него дорос: хеш на меньшей высоте пришлось бы спрашивать отдельным
// запросом, а его может обслужить отставшая реплика со старой веткой. По I1
// отметка распространяется на всех предков. Расхождение хеша на этой высоте -
// доказательство реорганизации, как и в Step
func (s *Syncer) markFinality(ctx context.Context, st entity.SyncState, heads entity.Heads) (*entity.Reorg, error) {
	tags := []struct {
		f       entity.Finality
		head    *entity.Header
		current *entity.BlockRef
	}{
		{entity.FinalityFinalized, heads.Finalized, st.Finalized},
		{entity.FinalitySafe, heads.Safe, st.Safe},
	}
	for _, tag := range tags {
		if tag.head == nil {
			continue
		}
		n := tag.head.Number
		if n > st.Tip.Number || n < *st.Anchor || (tag.current != nil && tag.current.Number >= n) {
			continue
		}

		err := s.store.MarkFinality(ctx, tag.f, tag.head.Ref())
		if errors.Is(err, repo.ErrFinalityConflict) {
			// сохранённый блок на этой высоте не канонический: откатываемся, а
			// пометку поставит один из следующих шагов
			res, rerr := s.handleReorg(ctx, st)
			return res.Reorg, rerr
		}
		if err != nil {
			return nil, fmt.Errorf("markFinality %s %d: %w", tag.f, n, err)
		}
		// finalized тянет за собой safe - освежаем отметку, чтобы не сверять повторно
		if tag.f == entity.FinalityFinalized {
			ref := tag.head.Ref()
			st.Finalized = &ref
			if st.Safe == nil || st.Safe.Number < ref.Number {
				st.Safe = &ref
			}
		}
	}
	return nil, nil
}

// suspect учитывает подозрительное наблюдение; true - повторилось достаточно
// раз подряд, чтобы действовать
func (s *Syncer) suspect(kind string) bool {
	s.suspects++
	s.metrics.Inconsistent(kind)
	s.log.Warn("syncer: suspicious observation", slog.String("kind", kind),
		slog.Int("count", s.suspects), slog.Int("threshold", s.cfg.SuspectThreshold))
	return s.suspects >= s.cfg.SuspectThreshold
}

func (s *Syncer) halt(ctx context.Context, reason string) error {
	s.log.Error("syncer: halted", slog.String("reason", reason))
	s.metrics.Halted()
	if err := s.store.Halt(ctx, reason); err != nil {
		return fmt.Errorf("halt: %w (reason: %s)", err, reason)
	}
	return fmt.Errorf("%w: %s", ErrHalted, reason)
}

// linkedPrefix - самый длинный связный префикс батча. Разрыв внутри батча
// значит, что цепочка поменялась, пока мы её выкачивали; остаток заберём
// следующим шагом, и расхождение там обнаружится обычным путём
func linkedPrefix(blocks []entity.Block) []entity.Block {
	for i := 1; i < len(blocks); i++ {
		if blocks[i].ParentHash != blocks[i-1].Hash || blocks[i].Number != blocks[i-1].Number+1 {
			return blocks[:i]
		}
	}
	return blocks
}

func headNumbers(h entity.Heads) entity.HeadNumbers {
	hn := entity.HeadNumbers{Latest: h.Latest.Number}
	if h.Safe != nil {
		hn.Safe = h.Safe.Number
	}
	if h.Finalized != nil {
		hn.Finalized = h.Finalized.Number
	}
	return hn
}

func refNumber(r *entity.BlockRef) any {
	if r == nil {
		return "none"
	}
	return r.Number
}

// sub - вычитание без переполнения снизу
func sub(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

type noopMetrics struct{}

func (noopMetrics) Heads(entity.HeadNumbers)          {}
func (noopMetrics) Appended(int, int, uint64)         {}
func (noopMetrics) Reorg(entity.Reorg, time.Duration) {}
func (noopMetrics) Inconsistent(string)               {}
func (noopMetrics) Halted()                           {}
