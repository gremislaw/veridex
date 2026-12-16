package reorgwatch

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Observation - сырая запись опроса провайдера
type Observation struct {
	Chain, Provider string
	ObservedAt      time.Time
	Latest          Block
	Finalized       *Block
}

// Interval - интервал непрерывного наблюдения провайдера (знаменатель N)
type Interval struct {
	ID                      int64
	Chain, Provider         string
	StartedAt, StoppedAt    time.Time
	StartNumber, StopNumber uint64
}

// ReorgEvent - реорганизация, замеченная провайдером
type ReorgEvent struct {
	Chain, Provider string
	ObservedAt      time.Time
	Reorg           Reorg
	FinalizedNumber *uint64
}

// Store - хранилище наблюдателя. Наблюдения и события только дописываются;
// единственное обновление - конец интервала
type Store interface {
	AddObservation(ctx context.Context, o Observation) error
	// OpenInterval идемпотентна по (chain, provider, started_at)
	OpenInterval(ctx context.Context, iv Interval) (int64, error)
	TouchInterval(ctx context.Context, id int64, at time.Time, number uint64) error
	// AddReorg идемпотентна по (chain, provider, old_head, new_head)
	AddReorg(ctx context.Context, e ReorgEvent) error
}

// PGStore - реализация на PostgreSQL (схема из search_path пула)
type PGStore struct {
	pool *pgxpool.Pool
}

func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

func (s *PGStore) AddObservation(ctx context.Context, o Observation) error {
	var finNum *int64
	var finHash *string
	if o.Finalized != nil {
		n := int64(o.Finalized.Number)
		finNum, finHash = &n, &o.Finalized.Hash
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO observations (chain, provider, observed_at, latest_number, latest_hash, parent_hash, finalized_number, finalized_hash)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (chain, provider, observed_at) DO NOTHING`,
		o.Chain, o.Provider, o.ObservedAt, int64(o.Latest.Number), o.Latest.Hash, o.Latest.Parent, finNum, finHash)
	if err != nil {
		return fmt.Errorf("AddObservation: %w", err)
	}
	return nil
}

func (s *PGStore) OpenInterval(ctx context.Context, iv Interval) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
INSERT INTO intervals (chain, provider, started_at, start_number, stopped_at, stop_number)
VALUES ($1, $2, $3, $4, $3, $4)
ON CONFLICT (chain, provider, started_at) DO UPDATE SET chain = EXCLUDED.chain
RETURNING id`,
		iv.Chain, iv.Provider, iv.StartedAt, int64(iv.StartNumber)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("OpenInterval: %w", err)
	}
	return id, nil
}

func (s *PGStore) TouchInterval(ctx context.Context, id int64, at time.Time, number uint64) error {
	// GREATEST: пульс не должен укорачивать интервал
	_, err := s.pool.Exec(ctx, `
UPDATE intervals SET stopped_at = GREATEST(stopped_at, $2), stop_number = GREATEST(stop_number, $3) WHERE id = $1`,
		id, at, int64(number))
	if err != nil {
		return fmt.Errorf("TouchInterval: %w", err)
	}
	return nil
}

func (s *PGStore) AddReorg(ctx context.Context, e ReorgEvent) error {
	var fin *int64
	if e.FinalizedNumber != nil {
		n := int64(*e.FinalizedNumber)
		fin = &n
	}
	r := e.Reorg
	_, err := s.pool.Exec(ctx, `
INSERT INTO reorgs (chain, provider, observed_at, old_head_number, old_head_hash, new_head_number, new_head_hash,
                    lca_number, lca_hash, depth, orphaned, finalized_number)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (chain, provider, old_head_hash, new_head_hash) DO NOTHING`,
		e.Chain, e.Provider, e.ObservedAt, int64(r.OldHead.Number), r.OldHead.Hash, int64(r.NewHead.Number), r.NewHead.Hash,
		int64(r.LCA.Number), r.LCA.Hash, int32(r.Depth), r.Orphaned, fin)
	if err != nil {
		return fmt.Errorf("AddReorg: %w", err)
	}
	return nil
}

// ListReorgs возвращает события (chain == "" - всех сетей) в порядке обнаружения
func (s *PGStore) ListReorgs(ctx context.Context, chain string) ([]ReorgEvent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT chain, provider, observed_at, old_head_number, old_head_hash, new_head_number, new_head_hash,
       lca_number, lca_hash, depth, orphaned, finalized_number
FROM reorgs WHERE ($1 = '' OR chain = $1) ORDER BY observed_at, id`, chain)
	if err != nil {
		return nil, fmt.Errorf("ListReorgs: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ReorgEvent, error) {
		var e ReorgEvent
		var on, nn, ln int64
		var depth int32
		var fin *int64
		r := &e.Reorg
		if err := row.Scan(&e.Chain, &e.Provider, &e.ObservedAt, &on, &r.OldHead.Hash, &nn, &r.NewHead.Hash,
			&ln, &r.LCA.Hash, &depth, &r.Orphaned, &fin); err != nil {
			return e, err
		}
		r.OldHead.Number, r.NewHead.Number, r.LCA.Number, r.Depth = uint64(on), uint64(nn), uint64(ln), uint64(depth)
		if fin != nil {
			u := uint64(*fin)
			e.FinalizedNumber = &u
		}
		return e, nil
	})
}

// ListIntervals возвращает интервалы наблюдения (chain == "" - всех сетей)
func (s *PGStore) ListIntervals(ctx context.Context, chain string) ([]Interval, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, chain, provider, started_at, start_number, stopped_at, stop_number
FROM intervals WHERE ($1 = '' OR chain = $1) ORDER BY started_at, id`, chain)
	if err != nil {
		return nil, fmt.Errorf("ListIntervals: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Interval, error) {
		var iv Interval
		var sn, en int64
		if err := row.Scan(&iv.ID, &iv.Chain, &iv.Provider, &iv.StartedAt, &sn, &iv.StoppedAt, &en); err != nil {
			return iv, err
		}
		iv.StartNumber, iv.StopNumber = uint64(sn), uint64(en)
		return iv, nil
	})
}
