package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/repo/postgres"
)

func TestWriterLockIsExclusive(t *testing.T) {
	pool := NewTestPool(t)
	ctx := context.Background()

	first, err := postgres.AcquireWriterLock(ctx, pool, "lock_test", 10*time.Millisecond, nil)
	require.NoError(t, err)
	require.NoError(t, first.Check(ctx))

	waitCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	waits := 0
	_, err = postgres.AcquireWriterLock(waitCtx, pool, "lock_test", 10*time.Millisecond, func() { waits++ })
	assert.ErrorIs(t, err, context.DeadlineExceeded, "второй писатель должен ждать")
	assert.Positive(t, waits)

	first.Release()
	second, err := postgres.AcquireWriterLock(ctx, pool, "lock_test", 10*time.Millisecond, nil)
	require.NoError(t, err, "после освобождения блокировку берёт другой")
	second.Release()
}

// Защита в глубину: даже SQL мимо ChainStore не удаляет финализированный блок,
// а удаление обычного блока каскадом уносит его логи
func TestSchemaGuards(t *testing.T) {
	pool := NewTestPool(t)
	ctx := context.Background()
	store := postgres.NewChainStore(pool)
	require.NoError(t, store.Init(ctx, 1, "f"))

	blocks := chainWithLogs(t, 4)
	require.NoError(t, store.Append(ctx, blocks))
	require.NoError(t, store.MarkFinality(ctx, 2, blocks[1].Ref()))

	_, err := pool.Exec(ctx, `DELETE FROM blocks WHERE number = $1`, int64(blocks[0].Number))
	require.Error(t, err, "триггер должен запретить удаление финализированного блока")

	var before, after int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE block_number = $1`, int64(blocks[3].Number)).Scan(&before))
	_, err = pool.Exec(ctx, `DELETE FROM blocks WHERE number = $1`, int64(blocks[3].Number))
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE block_number = $1`, int64(blocks[3].Number)).Scan(&after))
	assert.Positive(t, before)
	assert.Zero(t, after, "логи уходят каскадом")
}
