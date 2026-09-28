package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrLockLost - соединение, державшее блокировку, закрылось; блокировку мог
// забрать другой экземпляр
var ErrLockLost = errors.New("writer lock lost")

// WriterLock - единственный писатель на цепочку. Держится session-level advisory
// lock на отдельном соединении пула: пока соединение живо, второй индексатор
// той же схемы ждёт. Ключ - хеш имени схемы, поэтому разные цепочки не мешают друг другу
type WriterLock struct {
	conn *pgxpool.Conn
}

// AcquireWriterLock ждёт блокировку, опрашивая раз в interval. Второй экземпляр
// так работает в режиме горячего резерва
func AcquireWriterLock(ctx context.Context, pool *pgxpool.Pool, schema string, interval time.Duration, onWait func()) (*WriterLock, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("AcquireWriterLock conn: %w", err)
	}
	for {
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, "veridex:"+schema).Scan(&ok); err != nil {
			conn.Release()
			return nil, fmt.Errorf("AcquireWriterLock: %w", err)
		}
		if ok {
			return &WriterLock{conn: conn}, nil
		}
		if onWait != nil {
			onWait()
		}
		select {
		case <-ctx.Done():
			conn.Release()
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// Check - соединение с блокировкой ещё живо
func (l *WriterLock) Check(ctx context.Context) error {
	if err := l.conn.Ping(ctx); err != nil {
		return fmt.Errorf("%w: %v", ErrLockLost, err)
	}
	return nil
}

// Release отпускает блокировку. Соединение уничтожается, а не возвращается в
// пул: так блокировка гарантированно снимается даже при ошибке unlock
func (l *WriterLock) Release() {
	l.conn.Hijack().Close(context.Background())
}
