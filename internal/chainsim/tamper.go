package chainsim

import (
	"math/big"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// TamperMode - набор режимов подмены. Подмена только в ответах, каноничная цепочка не меняется
type TamperMode uint32

const (
	// TamperLogData меняет data первого лога блока
	TamperLogData TamperMode = 1 << iota
	// TamperHideLog скрывает последний лог блока
	TamperHideLog
	// TamperReorder меняет местами первые две квитанции
	TamperReorder
	// TamperHeader меняет поле заголовка, оставляя заявленный хеш прежним
	TamperHeader
	// TamperTxHash подменяет txHash в квитанциях и логах
	TamperTxHash
	// TamperTx подменяет первую транзакцию блока
	TamperTx
	// TamperParent ставит чужой parentHash; заявленный хеш пересчитан под подменённый заголовок
	TamperParent
)

// Tamper - режимы подмены и высота, начиная с которой они действуют
type Tamper struct {
	Modes TamperMode
	From  uint64
}

// SetTamper включает подмену для блоков с высоты from; Modes=0 выключает
func (s *Sim) SetTamper(modes TamperMode, from uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tamper = Tamper{Modes: modes, From: from}
}

func cloneBlock(b *Block) *Block {
	c := &Block{
		Header:   types.CopyHeader(b.Header),
		Hash:     b.Hash,
		Txs:      append(types.Transactions(nil), b.Txs...),
		Receipts: make(types.Receipts, len(b.Receipts)),
	}
	for i, r := range b.Receipts {
		nr := *r
		nr.Logs = make([]*types.Log, len(r.Logs))
		for j, l := range r.Logs {
			nl := *l
			nl.Data = append([]byte(nil), l.Data...)
			nr.Logs[j] = &nl
		}
		c.Receipts[i] = &nr
	}
	return c
}

// present возвращает блок так, как его отдаёт сервер: при активной подмене - изменённую копию
func (s *Sim) present(b *Block) *Block {
	t := s.tamper
	if t.Modes == 0 || b.Number() < t.From || b.Number() == 0 {
		return b
	}
	c := cloneBlock(b)
	rs := c.Receipts
	if t.Modes&TamperLogData != 0 {
		for _, r := range rs {
			if len(r.Logs) > 0 {
				r.Logs[0].Data = append([]byte{0xff}, r.Logs[0].Data...)
				break
			}
		}
	}
	if t.Modes&TamperHideLog != 0 {
		for i := len(rs) - 1; i >= 0; i-- {
			if n := len(rs[i].Logs); n > 0 {
				rs[i].Logs = rs[i].Logs[:n-1]
				break
			}
		}
	}
	if t.Modes&TamperReorder != 0 && len(rs) >= 2 {
		rs[0], rs[1] = rs[1], rs[0]
	}
	if t.Modes&TamperTxHash != 0 {
		for _, r := range rs {
			r.TxHash = crypto.Keccak256Hash(r.TxHash[:])
			for _, l := range r.Logs {
				l.TxHash = r.TxHash
			}
		}
	}
	if t.Modes&TamperTx != 0 && len(c.Txs) > 0 {
		c.Txs[0] = s.forgedTx()
	}
	if t.Modes&TamperHeader != 0 {
		c.Header.GasUsed++
	}
	if t.Modes&TamperParent != 0 {
		c.Header.ParentHash = crypto.Keccak256Hash(c.Header.ParentHash[:])
		c.Hash = c.Header.Hash()
	}
	return c
}

// forgedTx не трогает счётчики nonce и rng: present вызывается под RLock
func (s *Sim) forgedTx() *types.Transaction {
	to := s.contract(0)
	tx, err := types.SignTx(types.NewTx(&types.LegacyTx{
		Nonce: 1 << 40, To: &to, Gas: txGas, GasPrice: big.NewInt(gasPrice), Data: []byte("forged"),
	}), s.signer, s.keys[0])
	if err != nil {
		panic("chainsim: sign tx: " + err.Error())
	}
	return tx
}
