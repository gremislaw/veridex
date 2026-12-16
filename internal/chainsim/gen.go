package chainsim

import (
	"encoding/binary"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

const (
	gasLimit   = 30_000_000
	baseFee    = 1_000_000_000
	gasPrice   = 2 * baseFee
	txGas      = 100_000
	baseTxGas  = 21_000
	perLogGas  = 2_000
	maxLogsTx  = 3
	contractsN = 4
)

func (s *Sim) randHash() common.Hash {
	var h common.Hash
	for i := 0; i < 32; i += 8 {
		binary.BigEndian.PutUint64(h[i:], s.rng.Uint64())
	}
	return h
}

func (s *Sim) randBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(s.rng.Uint32())
	}
	return b
}

func (s *Sim) contract(i int) common.Address {
	return common.BytesToAddress(crypto.Keccak256([]byte{'c', byte(i)}))
}

// signedTx строит подписанную транзакцию детерминированным ключом отправителя
func (s *Sim) signedTx(sender int, to common.Address, data []byte, legacy bool) *types.Transaction {
	nonce := s.nonces[sender]
	s.nonces[sender]++
	var inner types.TxData
	if legacy {
		inner = &types.LegacyTx{
			Nonce: nonce, To: &to, Gas: txGas, GasPrice: big.NewInt(gasPrice),
			Value: big.NewInt(int64(s.rng.Uint32())), Data: data,
		}
	} else {
		inner = &types.DynamicFeeTx{
			ChainID: new(big.Int).SetUint64(s.cfg.ChainID), Nonce: nonce, To: &to, Gas: txGas,
			GasTipCap: big.NewInt(baseFee), GasFeeCap: big.NewInt(3 * baseFee),
			Value: big.NewInt(int64(s.rng.Uint32())), Data: data,
		}
	}
	tx, err := types.SignTx(types.NewTx(inner), s.signer, s.keys[sender])
	if err != nil {
		panic("chainsim: sign tx: " + err.Error()) // ключ и подписант заданы нами
	}
	return tx
}

// buildBlock строит корректный блок-потомок parent: корни и bloom считаются от содержимого
func (s *Sim) buildBlock(parent *types.Header) *Block {
	num := new(big.Int).Add(parent.Number, big.NewInt(1))
	ntx := 2 + s.rng.IntN(s.cfg.MaxTxPerBlock-1)

	var (
		txs      = make(types.Transactions, 0, ntx)
		receipts = make(types.Receipts, 0, ntx)
		cumGas   uint64
		logIdx   uint
	)
	for i := 0; i < ntx; i++ {
		to := s.contract(s.rng.IntN(contractsN))
		legacy := s.rng.IntN(2) == 0
		tx := s.signedTx(s.rng.IntN(len(s.keys)), to, s.randBytes(4+s.rng.IntN(32)), legacy)

		nlogs := 1 + s.rng.IntN(maxLogsTx)
		logs := make([]*types.Log, 0, nlogs)
		for j := 0; j < nlogs; j++ {
			logs = append(logs, &types.Log{
				Address: to,
				Topics: []common.Hash{
					crypto.Keccak256Hash([]byte{'e', byte(s.rng.IntN(4))}),
					common.BytesToHash(s.addrs[s.rng.IntN(len(s.addrs))].Bytes()),
				},
				Data:        s.randBytes(32 * (1 + s.rng.IntN(2))),
				BlockNumber: num.Uint64(),
				TxHash:      tx.Hash(),
				TxIndex:     uint(i),
				Index:       logIdx,
			})
			logIdx++
		}
		used := uint64(baseTxGas + perLogGas*nlogs)
		cumGas += used
		r := &types.Receipt{
			Type:              tx.Type(),
			Status:            types.ReceiptStatusSuccessful,
			CumulativeGasUsed: cumGas,
			Logs:              logs,
			TxHash:            tx.Hash(),
			GasUsed:           used,
			EffectiveGasPrice: big.NewInt(gasPrice),
			BlockNumber:       num,
			TransactionIndex:  uint(i),
		}
		r.Bloom = types.CreateBloom(r)
		txs = append(txs, tx)
		receipts = append(receipts, r)
	}

	extra := make([]byte, 8)
	binary.BigEndian.PutUint64(extra, s.forkSeq)
	h := &types.Header{
		ParentHash:  parent.Hash(),
		UncleHash:   types.EmptyUncleHash,
		Coinbase:    s.addrs[0],
		Root:        s.randHash(),
		TxHash:      types.DeriveSha(txs, trie.NewStackTrie(nil)),
		ReceiptHash: types.DeriveSha(receipts, trie.NewStackTrie(nil)),
		Bloom:       types.MergeBloom(receipts),
		Difficulty:  new(big.Int),
		Number:      num,
		GasLimit:    gasLimit,
		GasUsed:     cumGas,
		Time:        parent.Time + s.cfg.BlockTime,
		Extra:       extra,
		BaseFee:     big.NewInt(baseFee),
	}
	hash := h.Hash()
	for _, r := range receipts {
		r.BlockHash = hash
		for _, l := range r.Logs {
			l.BlockHash = hash
		}
	}
	return &Block{Header: h, Hash: hash, Txs: txs, Receipts: receipts}
}
