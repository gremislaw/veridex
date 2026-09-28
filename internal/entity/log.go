package entity

import "github.com/ethereum/go-ethereum/common"

// Log - событие смарт-контракта. LogIndex - позиция лога во всём блоке, а не в
// транзакции: так его отдаёт JSON-RPC, и пара (BlockNumber, LogIndex) однозначно
// определяет лог в канонической цепочке
type Log struct {
	BlockNumber uint64
	BlockHash   common.Hash
	LogIndex    uint
	TxHash      common.Hash
	TxIndex     uint
	Address     common.Address
	Topics      []common.Hash
	Data        []byte
}
