package entity

import "fmt"

// VerificationLevel - что проверено у блока перед записью. Уровни вложены:
// каждый следующий включает проверки предыдущего
type VerificationLevel uint8

const (
	// VerifyNone - данным RPC доверяем как есть
	VerifyNone VerificationLevel = iota
	// VerifyHeader - хеш заголовка пересчитан локально, parentHash связывает блоки,
	// адрес и топики каждого лога входят в logsBloom. Пропуск лога этим не ловится
	VerifyHeader
	// VerifyReceipts - корень дерева всех квитанций блока совпал с receiptsRoot:
	// логи полны и не подменены
	VerifyReceipts
	// VerifyFull - дополнительно корень транзакций совпал с transactionsRoot, и
	// tx_hash каждого лога доказан, а не взят из ответа RPC
	VerifyFull
)

func (v VerificationLevel) String() string {
	switch v {
	case VerifyNone:
		return "none"
	case VerifyHeader:
		return "header"
	case VerifyReceipts:
		return "receipts"
	case VerifyFull:
		return "full"
	}
	return fmt.Sprintf("verification(%d)", uint8(v))
}

func ParseVerificationLevel(s string) (VerificationLevel, error) {
	switch s {
	case "none":
		return VerifyNone, nil
	case "header":
		return VerifyHeader, nil
	case "receipts":
		return VerifyReceipts, nil
	case "full":
		return VerifyFull, nil
	}
	return 0, fmt.Errorf("unknown verification level %q, want none|header|receipts|full", s)
}
