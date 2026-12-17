package postgres

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gremislaw/veridex/internal/entity"
	"github.com/gremislaw/veridex/internal/repo"
)

// LogReader - чтение логов для API. Пул открыт с search_path на схему цепочки
type LogReader struct {
	pool *pgxpool.Pool
}

func NewLogReader(pool *pgxpool.Pool) *LogReader {
	return &LogReader{pool: pool}
}

// Logs - страница логов в порядке (block_number, log_index) с keyset-пагинацией.
// Результат на один элемент длиннее Limit означает, что следующая страница есть
func (r *LogReader) Logs(ctx context.Context, q repo.LogQuery) ([]entity.Log, error) {
	var addr, topic0 []byte
	if q.Address != nil {
		addr = q.Address.Bytes()
	}
	if q.Topic0 != nil {
		topic0 = q.Topic0.Bytes()
	}
	var cursorBlock, cursorIndex int64 = -1, -1
	if q.After != nil {
		cursorBlock, cursorIndex = int64(q.After.BlockNumber), int64(q.After.LogIndex)
	}
	rows, err := r.pool.Query(ctx, `
		SELECT l.block_number, l.log_index, l.block_hash, l.tx_hash, l.tx_index, l.address,
		       l.topic0, l.topic1, l.topic2, l.topic3, l.data
		FROM logs l
		JOIN blocks b ON b.number = l.block_number
		WHERE l.block_number BETWEEN $1 AND $2
		  AND ($3::bytea IS NULL OR l.address = $3)
		  AND ($4::bytea IS NULL OR l.topic0 = $4)
		  AND b.finality >= $5
		  AND (l.block_number, l.log_index) > ($6, $7)
		ORDER BY l.block_number, l.log_index
		LIMIT $8`,
		int64(q.FromBlock), int64(q.ToBlock), addr, topic0, int16(q.MinFinality),
		cursorBlock, cursorIndex, q.Limit+1,
	)
	if err != nil {
		return nil, fmt.Errorf("Logs: %w", err)
	}
	defer rows.Close()

	var out []entity.Log
	for rows.Next() {
		var (
			num                  int64
			idx, txIdx           int32
			bh, txh, a           []byte
			t0, t1, t2, t3, data []byte
		)
		if err := rows.Scan(&num, &idx, &bh, &txh, &txIdx, &a, &t0, &t1, &t2, &t3, &data); err != nil {
			return nil, fmt.Errorf("Logs scan: %w", err)
		}
		l := entity.Log{
			BlockNumber: uint64(num),
			BlockHash:   common.BytesToHash(bh),
			LogIndex:    uint(idx),
			TxHash:      common.BytesToHash(txh),
			TxIndex:     uint(txIdx),
			Address:     common.BytesToAddress(a),
			Data:        data,
		}
		for _, t := range [][]byte{t0, t1, t2, t3} {
			if t == nil {
				break
			}
			l.Topics = append(l.Topics, common.BytesToHash(t))
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Logs rows: %w", err)
	}
	return out, nil
}
