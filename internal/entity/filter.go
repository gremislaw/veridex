package entity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/ethereum/go-ethereum/common"
)

// LogFilter - какие логи сохранять. Пустой список означает «любой»
type LogFilter struct {
	Addresses []common.Address
	Topics0   []common.Hash
}

func (f LogFilter) Match(l Log) bool {
	if len(f.Addresses) > 0 && !slices.Contains(f.Addresses, l.Address) {
		return false
	}
	if len(f.Topics0) > 0 {
		if len(l.Topics) == 0 || !slices.Contains(f.Topics0, l.Topics[0]) {
			return false
		}
	}
	return true
}

// Fingerprint - отпечаток фильтра, не зависящий от порядка. Хранится рядом с
// данными: запуск с другим фильтром на заполненной схеме дал бы разнородные
// данные, а это заметно только по отпечатку
func (f LogFilter) Fingerprint() string {
	addrs := slices.Clone(f.Addresses)
	slices.SortFunc(addrs, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	addrs = slices.Compact(addrs)
	topics := slices.Clone(f.Topics0)
	slices.SortFunc(topics, func(a, b common.Hash) int { return bytes.Compare(a[:], b[:]) })
	topics = slices.Compact(topics)

	h := sha256.New()
	h.Write([]byte("addresses"))
	for _, a := range addrs {
		h.Write(a[:])
	}
	h.Write([]byte("topics0"))
	for _, t := range topics {
		h.Write(t[:])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
