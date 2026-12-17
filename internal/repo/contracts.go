package repo

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/gremislaw/veridex/internal/entity"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrTipMismatch - первый блок батча не ссылается на текущий tip. Значит,
	// курсор сдвинул кто-то другой или вызывающий работает по устаревшему tip
	ErrTipMismatch = errors.New("tip mismatch")
	// ErrNotLinked - блоки внутри батча не связаны parentHash
	ErrNotLinked = errors.New("blocks are not linked")
	// ErrFinalizedRollback - откат задел финализированный блок
	ErrFinalizedRollback = errors.New("rollback of finalized block")
	// ErrFinalityConflict - на помечаемой высоте сохранён блок с другим хешем
	ErrFinalityConflict = errors.New("finality conflict")
	// ErrConfigMismatch - хранилище заполнено для другой сети или другого фильтра
	ErrConfigMismatch = errors.New("store config mismatch")
	// ErrInvalidBlock - блок противоречит сам себе: лог ссылается на другой блок,
	// индексы логов повторяются
	ErrInvalidBlock = errors.New("invalid block")
	// ErrAncestorMismatch - предок, до которого просят откатиться, не совпадает с
	// сохранённым блоком на этой высоте
	ErrAncestorMismatch = errors.New("ancestor mismatch")
)

// ChainStore - хранилище одной цепочки. Каждый метод, меняющий данные, атомарен:
// после сбоя хранилище остаётся в состоянии до вызова или после него. До Init
// остальные методы возвращают ErrNotFound
type ChainStore interface {
	// Init при первом вызове фиксирует chain_id и отпечаток фильтра, при
	// повторных сверяет их и возвращает ErrConfigMismatch
	Init(ctx context.Context, chainID uint64, filterHash string) error
	// State - курсор и служебные поля
	State(ctx context.Context) (entity.SyncState, error)
	// HeaderAt - сохранённый заголовок на высоте n; ErrNotFound, если блока нет
	HeaderAt(ctx context.Context, n uint64) (entity.Header, error)
	// Headers - сохранённые заголовки [from, to] по возрастанию, только существующие
	Headers(ctx context.Context, from, to uint64) ([]entity.Header, error)
	// Block - сохранённый блок на высоте n с логами (по возрастанию LogIndex) и
	// финальностью; ErrNotFound, если блока нет
	Block(ctx context.Context, n uint64) (entity.Block, error)
	// Append дописывает блоки и сдвигает курсор. Пустое хранилище принимает любой
	// первый блок и запоминает его высоту как якорь; иначе blocks[0] обязан ссылаться
	// на tip (ErrTipMismatch), а блоки - друг на друга (ErrNotLinked). Блоки
	// сохраняются как unsafe, поле Finality входа игнорируется: финальность
	// меняет только MarkFinality
	Append(ctx context.Context, blocks []entity.Block) error
	// Rollback удаляет блоки выше reorg.Ancestor.Number вместе с логами, пишет
	// журнал и сдвигает курсор на предка. reorg.OldTip обязан совпасть с текущим
	// tip (ErrTipMismatch), хеш предка - с сохранённым (ErrAncestorMismatch).
	// Если предок ниже якоря, хранилище очищается целиком, а якорь сбрасывается.
	// Orphaned, Depth, LogsRemoved и ID заполняет хранилище
	Rollback(ctx context.Context, reorg entity.Reorg) (entity.Reorg, error)
	// MarkFinality помечает блоки до ref.Number включительно. Сохранённый хеш на
	// этой высоте обязан совпасть с ref.Hash (ErrFinalityConflict); пометка
	// никогда не понижается
	MarkFinality(ctx context.Context, f entity.Finality, ref entity.BlockRef) error
	// SaveHeads запоминает вершины, которые сообщил источник
	SaveHeads(ctx context.Context, heads entity.HeadNumbers) error
	// Halt фиксирует причину аварийной остановки; пустая строка снимает её
	Halt(ctx context.Context, reason string) error
	// Reorgs - последние записи журнала реорганизаций, новые первыми
	Reorgs(ctx context.Context, limit int) ([]entity.Reorg, error)
}

// LogCursor - позиция последнего отданного лога для keyset-пагинации
type LogCursor struct {
	BlockNumber uint64
	LogIndex    uint
}

// LogQuery - параметры выборки логов для API
type LogQuery struct {
	FromBlock, ToBlock uint64
	Address            *common.Address
	Topic0             *common.Hash
	// MinFinality - не ниже какой финальности отдавать блоки
	MinFinality entity.Finality
	After       *LogCursor
	// Limit - размер страницы; хранилище возвращает до Limit+1 записей
	Limit int
}

// LogReader - чтение логов
type LogReader interface {
	Logs(ctx context.Context, q LogQuery) ([]entity.Log, error)
}
