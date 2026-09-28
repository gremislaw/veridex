package entity

import (
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// Reorg - запись журнала реорганизаций. Ancestor - наименьший общий предок
// сохранённой и канонической веток, всё выше него удаляется
type Reorg struct {
	ID         int64
	DetectedAt time.Time
	OldTip     BlockRef
	// NewTip - канонический блок на той высоте, где обнаружилось расхождение
	NewTip      BlockRef
	Ancestor    BlockRef
	Depth       uint64
	Orphaned    []common.Hash
	LogsRemoved int64
}
