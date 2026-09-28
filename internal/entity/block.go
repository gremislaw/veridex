package entity

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// BlockRef - ссылка на блок: высота и хеш
type BlockRef struct {
	Number uint64
	Hash   common.Hash
}

// Header - часть заголовка, которой достаточно для проверки связности цепочки
// и поиска общего предка при реорганизации
type Header struct {
	Number     uint64
	Hash       common.Hash
	ParentHash common.Hash
	Time       uint64 // unix-время блока, секунды
}

func (h Header) Ref() BlockRef {
	return BlockRef{Number: h.Number, Hash: h.Hash}
}

// Block - блок в том виде, в каком он сохраняется: заголовок, корни, по которым
// шла верификация, и логи, прошедшие фильтр
type Block struct {
	Header
	ReceiptsRoot common.Hash
	TxRoot       common.Hash
	GasUsed      uint64
	BaseFee      *big.Int // nil до London
	TxCount      int
	// LogCount - сколько логов в блоке всего, до фильтра. Нужен, чтобы по базе
	// было видно, что блок не пустой, а логи просто не подошли под фильтр
	LogCount     int
	Verification VerificationLevel
	Finality     Finality
	Logs         []Log
}
