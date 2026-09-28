// Package storetest - общий набор контрактных тестов ChainStore и генератор
// тестовых цепочек. Любая реализация хранилища прогоняется через Run
package storetest

import (
	"encoding/binary"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/dekhovalyg/veridex/internal/entity"
)

// Chain строит n связанных блоков начиная с высоты start поверх parent.
// branch различает ветки от одного родителя: одинаковые (parent, branch) дают
// одинаковые блоки, разные branch - разные хеши
func Chain(start uint64, n int, parent common.Hash, branch uint64) []entity.Block {
	out := make([]entity.Block, 0, n)
	for i := 0; i < n; i++ {
		b := NewBlock(start+uint64(i), parent, branch)
		out = append(out, b)
		parent = b.Hash
	}
	return out
}

// NewBlock - детерминированный блок с 0..3 логами
func NewBlock(number uint64, parent common.Hash, branch uint64) entity.Block {
	var buf [16]byte
	binary.BigEndian.PutUint64(buf[:8], number)
	binary.BigEndian.PutUint64(buf[8:], branch)
	hash := crypto.Keccak256Hash(parent[:], buf[:])

	b := entity.Block{
		Header: entity.Header{
			Number:     number,
			Hash:       hash,
			ParentHash: parent,
			Time:       1_700_000_000 + number*12,
		},
		ReceiptsRoot: crypto.Keccak256Hash(hash[:], []byte("receipts")),
		TxRoot:       crypto.Keccak256Hash(hash[:], []byte("txs")),
		GasUsed:      21_000 * (number % 7),
		BaseFee:      big.NewInt(int64(1_000_000_000 + number%1000)),
		TxCount:      int(number % 5),
		Verification: entity.VerifyReceipts,
	}
	nLogs := int(hash[0] % 4)
	for i := 0; i < nLogs; i++ {
		topics := []common.Hash{crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))}
		for j := 0; j < int(hash[1+i]%4); j++ {
			topics = append(topics, crypto.Keccak256Hash(hash[:], []byte{byte(i), byte(j)}))
		}
		b.Logs = append(b.Logs, entity.Log{
			BlockNumber: number,
			BlockHash:   hash,
			LogIndex:    uint(i),
			TxHash:      crypto.Keccak256Hash(hash[:], []byte{byte(i), 't'}),
			TxIndex:     uint(i / 2),
			Address:     common.BytesToAddress(hash[10:30]),
			Topics:      topics,
			Data:        hash[:8+i],
		})
	}
	b.LogCount = len(b.Logs) + int(hash[2]%3)
	return b
}
