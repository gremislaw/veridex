package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo"
)

// ChainStore - хранилище одной цепочки. Пул должен быть открыт с search_path
// на схему цепочки (pkg/postgres.New): SQL здесь без имени схемы
type ChainStore struct {
	pool *pgxpool.Pool
}

func NewChainStore(pool *pgxpool.Pool) *ChainStore {
	return &ChainStore{pool: pool}
}

var (
	blockColumns = []string{
		"number", "hash", "parent_hash", "block_time", "receipts_root", "tx_root",
		"gas_used", "base_fee", "tx_count", "log_count", "verification", "finality",
	}
	logColumns = []string{
		"block_number", "log_index", "block_hash", "tx_hash", "tx_index", "address",
		"topic0", "topic1", "topic2", "topic3", "data",
	}
)

func (s *ChainStore) Init(ctx context.Context, chainID uint64, filterHash string) error {
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO sync_state (id, chain_id, filter_hash) VALUES (1, $1, $2) ON CONFLICT (id) DO NOTHING`,
		int64(chainID), filterHash,
	); err != nil {
		return fmt.Errorf("Init insert: %w", err)
	}

	var gotChain int64
	var gotFilter string
	if err := s.pool.QueryRow(ctx, `SELECT chain_id, filter_hash FROM sync_state WHERE id = 1`).
		Scan(&gotChain, &gotFilter); err != nil {
		return fmt.Errorf("Init select: %w", err)
	}
	if uint64(gotChain) != chainID || gotFilter != filterHash {
		return fmt.Errorf("Init: stored chain %d filter %s: %w", gotChain, gotFilter, repo.ErrConfigMismatch)
	}
	return nil
}

func (s *ChainStore) State(ctx context.Context) (entity.SyncState, error) {
	var (
		st                               entity.SyncState
		chainID                          int64
		anchor, tipN, safeN, finN        *int64
		tipH, safeH, finH                []byte
		srcLatest, srcSafe, srcFinalized int64
	)
	err := s.pool.QueryRow(ctx, `
		SELECT chain_id, filter_hash, anchor_number, tip_number, tip_hash,
		       safe_number, safe_hash, finalized_number, finalized_hash,
		       source_latest, source_safe, source_finalized, halted_reason, updated_at
		FROM sync_state WHERE id = 1`,
	).Scan(&chainID, &st.FilterHash, &anchor, &tipN, &tipH, &safeN, &safeH, &finN, &finH,
		&srcLatest, &srcSafe, &srcFinalized, &st.HaltedReason, &st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return entity.SyncState{}, repo.ErrNotFound
	}
	if err != nil {
		return entity.SyncState{}, fmt.Errorf("State: %w", err)
	}

	st.ChainID = uint64(chainID)
	if anchor != nil {
		a := uint64(*anchor)
		st.Anchor = &a
	}
	st.Tip = ref(tipN, tipH)
	st.Safe = ref(safeN, safeH)
	st.Finalized = ref(finN, finH)
	st.SourceHeads = entity.HeadNumbers{
		Latest:    uint64(srcLatest),
		Safe:      uint64(srcSafe),
		Finalized: uint64(srcFinalized),
	}
	return st, nil
}

func (s *ChainStore) HeaderAt(ctx context.Context, n uint64) (entity.Header, error) {
	var h entity.Header
	var hash, parent []byte
	var ts time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT hash, parent_hash, block_time FROM blocks WHERE number = $1`, int64(n),
	).Scan(&hash, &parent, &ts)
	if errors.Is(err, pgx.ErrNoRows) {
		return h, repo.ErrNotFound
	}
	if err != nil {
		return h, fmt.Errorf("HeaderAt: %w", err)
	}
	return entity.Header{
		Number:     n,
		Hash:       common.BytesToHash(hash),
		ParentHash: common.BytesToHash(parent),
		Time:       uint64(ts.Unix()),
	}, nil
}

func (s *ChainStore) Headers(ctx context.Context, from, to uint64) ([]entity.Header, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT number, hash, parent_hash, block_time FROM blocks
		WHERE number BETWEEN $1 AND $2 ORDER BY number`,
		clampInt64(from), clampInt64(to),
	)
	if err != nil {
		return nil, fmt.Errorf("Headers: %w", err)
	}
	defer rows.Close()

	var out []entity.Header
	for rows.Next() {
		var n int64
		var hash, parent []byte
		var ts time.Time
		if err := rows.Scan(&n, &hash, &parent, &ts); err != nil {
			return nil, fmt.Errorf("Headers scan: %w", err)
		}
		out = append(out, entity.Header{
			Number:     uint64(n),
			Hash:       common.BytesToHash(hash),
			ParentHash: common.BytesToHash(parent),
			Time:       uint64(ts.Unix()),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Headers rows: %w", err)
	}
	return out, nil
}

func (s *ChainStore) Block(ctx context.Context, n uint64) (entity.Block, error) {
	var (
		b                          entity.Block
		hash, parent, rroot, troot []byte
		ts                         time.Time
		gasUsed                    int64
		baseFee                    pgtype.Numeric
		verification, finality     int16
		txCount, logCount          int32
	)
	err := s.pool.QueryRow(ctx, `
		SELECT hash, parent_hash, block_time, receipts_root, tx_root, gas_used, base_fee,
		       tx_count, log_count, verification, finality
		FROM blocks WHERE number = $1`, int64(n),
	).Scan(&hash, &parent, &ts, &rroot, &troot, &gasUsed, &baseFee, &txCount, &logCount, &verification, &finality)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, repo.ErrNotFound
	}
	if err != nil {
		return b, fmt.Errorf("Block: %w", err)
	}
	b = entity.Block{
		Header: entity.Header{
			Number:     n,
			Hash:       common.BytesToHash(hash),
			ParentHash: common.BytesToHash(parent),
			Time:       uint64(ts.Unix()),
		},
		ReceiptsRoot: common.BytesToHash(rroot),
		TxRoot:       common.BytesToHash(troot),
		GasUsed:      uint64(gasUsed),
		BaseFee:      numericToBig(baseFee),
		TxCount:      int(txCount),
		LogCount:     int(logCount),
		Verification: entity.VerificationLevel(verification),
		Finality:     entity.Finality(finality),
	}

	rows, err := s.pool.Query(ctx, `
		SELECT log_index, block_hash, tx_hash, tx_index, address, topic0, topic1, topic2, topic3, data
		FROM logs WHERE block_number = $1 ORDER BY log_index`, int64(n),
	)
	if err != nil {
		return b, fmt.Errorf("Block logs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			idx, txIdx           int32
			bh, txh, addr        []byte
			t0, t1, t2, t3, data []byte
		)
		if err := rows.Scan(&idx, &bh, &txh, &txIdx, &addr, &t0, &t1, &t2, &t3, &data); err != nil {
			return b, fmt.Errorf("Block logs scan: %w", err)
		}
		l := entity.Log{
			BlockNumber: n,
			BlockHash:   common.BytesToHash(bh),
			LogIndex:    uint(idx),
			TxHash:      common.BytesToHash(txh),
			TxIndex:     uint(txIdx),
			Address:     common.BytesToAddress(addr),
			Data:        data,
		}
		// топики хранятся колонками topic0..3; NULL означает, что топиков меньше
		for _, t := range [][]byte{t0, t1, t2, t3} {
			if t == nil {
				break
			}
			l.Topics = append(l.Topics, common.BytesToHash(t))
		}
		if l.Data == nil {
			l.Data = []byte{}
		}
		b.Logs = append(b.Logs, l)
	}
	if err := rows.Err(); err != nil {
		return b, fmt.Errorf("Block logs rows: %w", err)
	}
	return b, nil
}

func (s *ChainStore) Append(ctx context.Context, blocks []entity.Block) error {
	if len(blocks) == 0 {
		// Init мог ещё не вызываться: пустой батч не повод идти в базу, но
		// контракт требует ErrNotFound до Init
		_, err := s.State(ctx)
		return err
	}
	for i := range blocks {
		if i > 0 && (blocks[i].Number != blocks[i-1].Number+1 || blocks[i].ParentHash != blocks[i-1].Hash) {
			return repo.ErrNotLinked
		}
		if err := checkLogs(blocks[i]); err != nil {
			return err
		}
	}

	return s.inTx(ctx, func(tx pgx.Tx) error {
		tip, err := lockTip(ctx, tx)
		if err != nil {
			return err
		}
		if tip != nil && (blocks[0].Number != tip.Number+1 || blocks[0].ParentHash != tip.Hash) {
			return repo.ErrTipMismatch
		}

		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"blocks"}, blockColumns, blockRows(blocks)); err != nil {
			return fmt.Errorf("Append copy blocks: %w", mapPgErr(err))
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"logs"}, logColumns, logRows(blocks)); err != nil {
			return fmt.Errorf("Append copy logs: %w", mapPgErr(err))
		}

		last := blocks[len(blocks)-1]
		if _, err := tx.Exec(ctx, `
			UPDATE sync_state
			SET tip_number = $1, tip_hash = $2, anchor_number = COALESCE(anchor_number, $3), updated_at = NOW()
			WHERE id = 1`,
			int64(last.Number), last.Hash[:], int64(blocks[0].Number),
		); err != nil {
			return fmt.Errorf("Append update cursor: %w", err)
		}
		return nil
	})
}

func (s *ChainStore) Rollback(ctx context.Context, r entity.Reorg) (entity.Reorg, error) {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tip, err := lockTip(ctx, tx)
		if err != nil {
			return err
		}
		if tip == nil || r.OldTip != *tip || r.Ancestor.Number >= tip.Number {
			return repo.ErrTipMismatch
		}

		var anchor int64
		if err := tx.QueryRow(ctx, `SELECT anchor_number FROM sync_state WHERE id = 1`).Scan(&anchor); err != nil {
			return fmt.Errorf("Rollback anchor: %w", err)
		}
		keepAncestor := r.Ancestor.Number >= uint64(anchor)
		if keepAncestor {
			var hash []byte
			err := tx.QueryRow(ctx, `SELECT hash FROM blocks WHERE number = $1`, int64(r.Ancestor.Number)).Scan(&hash)
			if err != nil {
				return fmt.Errorf("Rollback ancestor: %w", err)
			}
			if common.BytesToHash(hash) != r.Ancestor.Hash {
				return repo.ErrAncestorMismatch
			}
		}

		from := int64(r.Ancestor.Number)
		if !keepAncestor {
			from = anchor - 1
		}
		var hasFinalized bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM blocks WHERE number > $1 AND finality = $2)`,
			from, int16(entity.FinalityFinalized),
		).Scan(&hasFinalized); err != nil {
			return fmt.Errorf("Rollback finalized check: %w", err)
		}
		if hasFinalized {
			return repo.ErrFinalizedRollback
		}

		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM logs WHERE block_number > $1`, from,
		).Scan(&r.LogsRemoved); err != nil {
			return fmt.Errorf("Rollback count logs: %w", err)
		}
		rows, err := tx.Query(ctx, `DELETE FROM blocks WHERE number > $1 RETURNING number, hash`, from)
		if err != nil {
			return fmt.Errorf("Rollback delete: %w", mapPgErr(err))
		}
		type orphan struct {
			n    int64
			hash []byte
		}
		var orphans []orphan
		for rows.Next() {
			var o orphan
			if err := rows.Scan(&o.n, &o.hash); err != nil {
				rows.Close()
				return fmt.Errorf("Rollback delete scan: %w", err)
			}
			orphans = append(orphans, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("Rollback delete rows: %w", mapPgErr(err))
		}
		// RETURNING не гарантирует порядок, а журнал хранит осиротевшие по возрастанию высоты
		slices.SortFunc(orphans, func(a, b orphan) int { return cmp.Compare(a.n, b.n) })
		r.Orphaned = make([]common.Hash, 0, len(orphans))
		for _, o := range orphans {
			r.Orphaned = append(r.Orphaned, common.BytesToHash(o.hash))
		}
		r.Depth = tip.Number - r.Ancestor.Number

		orphaned := make([][]byte, len(r.Orphaned))
		for i, h := range r.Orphaned {
			orphaned[i] = h[:]
		}
		var ancestorHash []byte
		if keepAncestor {
			ancestorHash = r.Ancestor.Hash[:]
		}
		var detectedAt *time.Time
		if !r.DetectedAt.IsZero() {
			detectedAt = &r.DetectedAt
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO reorgs (detected_at, old_tip_number, old_tip_hash, new_tip_number, new_tip_hash,
			                    ancestor_number, ancestor_hash, depth, orphaned, logs_removed)
			VALUES (COALESCE($1, NOW()), $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING id, detected_at`,
			detectedAt, int64(r.OldTip.Number), r.OldTip.Hash[:], int64(r.NewTip.Number), r.NewTip.Hash[:],
			int64(r.Ancestor.Number), ancestorHash, int64(r.Depth), orphaned, r.LogsRemoved,
		).Scan(&r.ID, &r.DetectedAt); err != nil {
			return fmt.Errorf("Rollback journal: %w", err)
		}

		if keepAncestor {
			_, err = tx.Exec(ctx, `
				UPDATE sync_state SET
					tip_number = $1, tip_hash = $2,
					safe_number = CASE WHEN safe_number > $1 THEN $1 ELSE safe_number END,
					safe_hash   = CASE WHEN safe_number > $1 THEN $2 ELSE safe_hash END,
					updated_at = NOW()
				WHERE id = 1`,
				int64(r.Ancestor.Number), r.Ancestor.Hash[:],
			)
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE sync_state SET
					tip_number = NULL, tip_hash = NULL, anchor_number = NULL,
					safe_number = NULL, safe_hash = NULL, updated_at = NOW()
				WHERE id = 1`)
		}
		if err != nil {
			return fmt.Errorf("Rollback update cursor: %w", err)
		}
		return nil
	})
	if err != nil {
		return entity.Reorg{}, err
	}
	return r, nil
}

func (s *ChainStore) MarkFinality(ctx context.Context, f entity.Finality, ref entity.BlockRef) error {
	if f != entity.FinalitySafe && f != entity.FinalityFinalized {
		return repo.ErrInvalidBlock
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var safeN, finN *int64
		err := tx.QueryRow(ctx,
			`SELECT safe_number, finalized_number FROM sync_state WHERE id = 1 FOR UPDATE`,
		).Scan(&safeN, &finN)
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("MarkFinality state: %w", err)
		}

		var hash []byte
		err = tx.QueryRow(ctx, `SELECT hash FROM blocks WHERE number = $1`, int64(ref.Number)).Scan(&hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("MarkFinality block: %w", err)
		}
		if common.BytesToHash(hash) != ref.Hash {
			return repo.ErrFinalityConflict
		}

		// блоки не выше текущей отметки уже помечены: по I1 отметка на высоте
		// распространяется на всех предков, поэтому обновляем только прирост
		prev := safeN
		if f == entity.FinalityFinalized {
			prev = finN
		}
		lower := int64(-1)
		if prev != nil {
			lower = *prev
		}
		if int64(ref.Number) <= lower {
			return nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE blocks SET finality = $1 WHERE number > $2 AND number <= $3 AND finality < $1`,
			int16(f), lower, int64(ref.Number),
		); err != nil {
			return fmt.Errorf("MarkFinality update blocks: %w", err)
		}

		if f == entity.FinalityFinalized {
			_, err = tx.Exec(ctx, `
				UPDATE sync_state SET
					finalized_number = $1, finalized_hash = $2,
					safe_number = GREATEST(COALESCE(safe_number, -1), $1),
					safe_hash = CASE WHEN COALESCE(safe_number, -1) < $1 THEN $2 ELSE safe_hash END,
					updated_at = NOW()
				WHERE id = 1`, int64(ref.Number), ref.Hash[:])
		} else {
			_, err = tx.Exec(ctx,
				`UPDATE sync_state SET safe_number = $1, safe_hash = $2, updated_at = NOW() WHERE id = 1`,
				int64(ref.Number), ref.Hash[:])
		}
		if err != nil {
			return fmt.Errorf("MarkFinality update state: %w", err)
		}
		return nil
	})
}

func (s *ChainStore) SaveHeads(ctx context.Context, h entity.HeadNumbers) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sync_state SET source_latest = $1, source_safe = $2, source_finalized = $3, updated_at = NOW()
		WHERE id = 1`, clampInt64(h.Latest), clampInt64(h.Safe), clampInt64(h.Finalized))
	if err != nil {
		return fmt.Errorf("SaveHeads: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

func (s *ChainStore) Halt(ctx context.Context, reason string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE sync_state SET halted_reason = $1, updated_at = NOW() WHERE id = 1`, reason)
	if err != nil {
		return fmt.Errorf("Halt: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

func (s *ChainStore) Reorgs(ctx context.Context, limit int) ([]entity.Reorg, error) {
	if _, err := s.State(ctx); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, detected_at, old_tip_number, old_tip_hash, new_tip_number, new_tip_hash,
		       ancestor_number, ancestor_hash, depth, orphaned, logs_removed
		FROM reorgs ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("Reorgs: %w", err)
	}
	defer rows.Close()

	var out []entity.Reorg
	for rows.Next() {
		var (
			r                       entity.Reorg
			oldN, newN, ancN, depth int64
			oldH, newH, ancH        []byte
			orphaned                [][]byte
		)
		if err := rows.Scan(&r.ID, &r.DetectedAt, &oldN, &oldH, &newN, &newH, &ancN, &ancH, &depth, &orphaned, &r.LogsRemoved); err != nil {
			return nil, fmt.Errorf("Reorgs scan: %w", err)
		}
		r.OldTip = entity.BlockRef{Number: uint64(oldN), Hash: common.BytesToHash(oldH)}
		r.NewTip = entity.BlockRef{Number: uint64(newN), Hash: common.BytesToHash(newH)}
		r.Ancestor = entity.BlockRef{Number: uint64(ancN), Hash: common.BytesToHash(ancH)}
		r.Depth = uint64(depth)
		r.Orphaned = make([]common.Hash, len(orphaned))
		for i, h := range orphaned {
			r.Orphaned[i] = common.BytesToHash(h)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Reorgs rows: %w", err)
	}
	return out, nil
}

func (s *ChainStore) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// defer, а не rollback по ошибке: при панике внутри fn транзакция иначе не
	// закрывается и коннект уходит из пула; после Commit это no-op
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// lockTip читает курсор под блокировкой строки sync_state: все изменения
// цепочки сериализуются на ней, даже если писателей по ошибке двое
func lockTip(ctx context.Context, tx pgx.Tx) (*entity.BlockRef, error) {
	var n *int64
	var h []byte
	err := tx.QueryRow(ctx, `SELECT tip_number, tip_hash FROM sync_state WHERE id = 1 FOR UPDATE`).Scan(&n, &h)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repo.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock tip: %w", err)
	}
	return ref(n, h), nil
}

func blockRows(blocks []entity.Block) pgx.CopyFromSource {
	return pgx.CopyFromSlice(len(blocks), func(i int) ([]any, error) {
		b := blocks[i]
		return []any{
			int64(b.Number), b.Hash[:], b.ParentHash[:], time.Unix(int64(b.Time), 0).UTC(),
			b.ReceiptsRoot[:], b.TxRoot[:], int64(b.GasUsed), bigToNumeric(b.BaseFee),
			int32(b.TxCount), int32(b.LogCount), int16(b.Verification), int16(entity.FinalityUnsafe),
		}, nil
	})
}

func logRows(blocks []entity.Block) pgx.CopyFromSource {
	var rows [][]any
	for _, b := range blocks {
		for _, l := range b.Logs {
			var topics [4][]byte
			for i := 0; i < len(l.Topics) && i < 4; i++ {
				topics[i] = l.Topics[i].Bytes()
			}
			data := l.Data
			if data == nil {
				data = []byte{}
			}
			rows = append(rows, []any{
				int64(l.BlockNumber), int32(l.LogIndex), l.BlockHash[:], l.TxHash[:], int32(l.TxIndex),
				l.Address[:], topics[0], topics[1], topics[2], topics[3], data,
			})
		}
	}
	return pgx.CopyFromRows(rows)
}

// checkLogs - те же проверки, что делают PK и FK таблицы logs, но до похода в
// базу: так ошибка получается типизированной, а не текстом нарушения ограничения
func checkLogs(b entity.Block) error {
	seen := make(map[uint]struct{}, len(b.Logs))
	for _, l := range b.Logs {
		if l.BlockNumber != b.Number || l.BlockHash != b.Hash || len(l.Topics) > 4 {
			return repo.ErrInvalidBlock
		}
		if _, dup := seen[l.LogIndex]; dup {
			return repo.ErrInvalidBlock
		}
		seen[l.LogIndex] = struct{}{}
	}
	return nil
}

func mapPgErr(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "23505": // unique_violation: блок на этой высоте уже есть
		return fmt.Errorf("%s: %w", pgErr.Message, repo.ErrTipMismatch)
	case "23503": // foreign_key_violation
		return fmt.Errorf("%s: %w", pgErr.Message, repo.ErrInvalidBlock)
	case "23000": // триггер защиты финализированных блоков
		return fmt.Errorf("%s: %w", pgErr.Message, repo.ErrFinalizedRollback)
	}
	return err
}

func ref(n *int64, h []byte) *entity.BlockRef {
	if n == nil {
		return nil
	}
	return &entity.BlockRef{Number: uint64(*n), Hash: common.BytesToHash(h)}
}

func bigToNumeric(v *big.Int) pgtype.Numeric {
	if v == nil {
		return pgtype.Numeric{}
	}
	return pgtype.Numeric{Int: new(big.Int).Set(v), Exp: 0, Valid: true}
}

func numericToBig(n pgtype.Numeric) *big.Int {
	if !n.Valid || n.Int == nil {
		return nil
	}
	v := new(big.Int).Set(n.Int)
	if n.Exp > 0 {
		v.Mul(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n.Exp)), nil))
	} else if n.Exp < 0 {
		v.Quo(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-n.Exp)), nil))
	}
	return v
}

// clampInt64 - высоты в BIGINT; значения больше MaxInt64 (например, to = ^0 в
// открытом диапазоне) превращаются в MaxInt64
func clampInt64(v uint64) int64 {
	const maxInt64 = 1<<63 - 1
	if v > maxInt64 {
		return maxInt64
	}
	return int64(v)
}
