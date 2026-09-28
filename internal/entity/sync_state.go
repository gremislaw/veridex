package entity

import "time"

// SyncState - курсор синхронизации и служебные поля цепочки
type SyncState struct {
	ChainID    uint64
	FilterHash string
	// Anchor - высота первого сохранённого блока. Задаётся при первом старте и
	// нужна как нижняя граница поиска общего предка
	Anchor *uint64
	// Tip - последний сохранённый блок; nil, пока хранилище пустое
	Tip *BlockRef
	// Safe и Finalized - последние сохранённые блоки с такой пометкой
	Safe      *BlockRef
	Finalized *BlockRef
	// SourceHeads - что источник сообщал в последний раз, для статуса и метрик
	SourceHeads  HeadNumbers
	HaltedReason string
	UpdatedAt    time.Time
}

type HeadNumbers struct {
	Latest    uint64
	Safe      uint64
	Finalized uint64
}
