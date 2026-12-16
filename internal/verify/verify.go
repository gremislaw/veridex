// Package verify - чистые функции проверки данных блока. Без сети и без БД:
// на входе то, что вернул RPC, на выходе - ошибка *entity.VerificationError.
package verify

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"

	"github.com/dekhovalyg/veridex/internal/entity"
)

func fail(number uint64, check string, want, got any) error {
	return &entity.VerificationError{
		Block: number,
		Check: check,
		Want:  fmt.Sprint(want),
		Got:   fmt.Sprint(got),
	}
}

// HeaderHash пересчитывает хеш заголовка и сверяет с ожидаемым (L1).
// Хеш считается только через header.Hash(): набор полей зависит от версии go-ethereum
func HeaderHash(h *types.Header, expected common.Hash) error {
	if got := h.Hash(); got != expected {
		return fail(h.Number.Uint64(), "header_hash", expected, got)
	}
	return nil
}

// Link проверяет, что child - прямой потомок parent (L1)
func Link(parent, child *types.Header) error {
	if child.Number.Uint64() != parent.Number.Uint64()+1 {
		return fail(child.Number.Uint64(), "number", parent.Number.Uint64()+1, child.Number.Uint64())
	}
	if child.ParentHash != parent.Hash() {
		return fail(child.Number.Uint64(), "parent_hash", parent.Hash(), child.ParentHash)
	}
	return nil
}

// BloomContains: адрес и все топики лога входят в logsBloom заголовка (L1).
// Это необходимое условие: Bloom допускает ложные срабатывания и не ловит пропуск лога
func BloomContains(h *types.Header, l *types.Log) error {
	number := h.Number.Uint64()
	if !h.Bloom.Test(l.Address.Bytes()) {
		return fail(number, "bloom_address", "in bloom", l.Address)
	}
	for _, t := range l.Topics {
		if !h.Bloom.Test(t.Bytes()) {
			return fail(number, "bloom_topic", "in bloom", t)
		}
	}
	return nil
}

// ReceiptsRoot: корень MPT квитанций равен header.ReceiptHash (L2)
func ReceiptsRoot(h *types.Header, rs types.Receipts) error {
	if got := types.DeriveSha(rs, trie.NewStackTrie(nil)); got != h.ReceiptHash {
		return fail(h.Number.Uint64(), "receipts_root", h.ReceiptHash, got)
	}
	return nil
}

// TxRoot: корень MPT транзакций равен header.TxHash, а квитанция i относится
// к транзакции i (L3)
func TxRoot(h *types.Header, txs types.Transactions, rs types.Receipts) error {
	number := h.Number.Uint64()
	if got := types.DeriveSha(txs, trie.NewStackTrie(nil)); got != h.TxHash {
		return fail(number, "tx_root", h.TxHash, got)
	}
	if len(txs) != len(rs) {
		return fail(number, "tx_receipt_count", len(txs), len(rs))
	}
	for i := range txs {
		if rs[i].TxHash != txs[i].Hash() {
			return fail(number, "receipt_tx_hash", txs[i].Hash(), rs[i].TxHash)
		}
	}
	return nil
}

// LogIndexes: logIndex идут подряд с нуля по всему блоку, а логи привязаны к блоку
func LogIndexes(h *types.Header, rs types.Receipts) error {
	number := h.Number.Uint64()
	hash := h.Hash()
	var want uint
	for _, r := range rs {
		for _, l := range r.Logs {
			if l.Index != want {
				return fail(number, "log_index", want, l.Index)
			}
			if l.BlockHash != hash {
				return fail(number, "log_block_hash", hash, l.BlockHash)
			}
			want++
		}
	}
	return nil
}

// Block применяет проверки до уровня level включительно
func Block(level entity.VerificationLevel, h *types.Header, expected common.Hash,
	txs types.Transactions, rs types.Receipts) error {
	if level >= entity.VerifyHeader {
		if err := HeaderHash(h, expected); err != nil {
			return err
		}
		for _, r := range rs {
			for _, l := range r.Logs {
				if err := BloomContains(h, l); err != nil {
					return err
				}
			}
		}
	}
	if level >= entity.VerifyReceipts {
		if err := ReceiptsRoot(h, rs); err != nil {
			return err
		}
		if err := LogIndexes(h, rs); err != nil {
			return err
		}
	}
	if level >= entity.VerifyFull {
		if err := TxRoot(h, txs, rs); err != nil {
			return err
		}
	}
	return nil
}
