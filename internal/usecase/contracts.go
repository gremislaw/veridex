package usecase

import (
	"context"

	"github.com/dekhovalyg/veridex/internal/entity"
)

// BlockSource - источник канонических блоков сети. Проверки выполняет сама
// реализация: всё, что она вернула, прошло проверки заявленного уровня
type BlockSource interface {
	// ChainID - идентификатор сети источника
	ChainID(ctx context.Context) (uint64, error)
	// Heads - latest/safe/finalized по мнению источника
	Heads(ctx context.Context) (entity.Heads, error)
	// Headers - канонические заголовки [from, to] по возрастанию. Если часть
	// высот источнику ещё неизвестна, возвращает непрерывный префикс, возможно
	// пустой. Связность заголовков между собой не гарантируется: её проверяет
	// вызывающий
	Headers(ctx context.Context, from, to uint64) ([]entity.Header, error)
	// Blocks - проверенные блоки [from, to] с отфильтрованными логами. Как и
	// Headers, может вернуть только префикс диапазона
	Blocks(ctx context.Context, from, to uint64) ([]entity.Block, error)
}
