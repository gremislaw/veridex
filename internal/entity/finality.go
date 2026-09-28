package entity

import "fmt"

// Finality - насколько блок защищён от реорганизации. Это свойство блока, а не
// состояние синхронизатора: одна и та же цепочка содержит блоки всех трёх видов
type Finality uint8

const (
	FinalityUnsafe Finality = iota
	FinalitySafe
	FinalityFinalized
)

func (f Finality) String() string {
	switch f {
	case FinalityUnsafe:
		return "unsafe"
	case FinalitySafe:
		return "safe"
	case FinalityFinalized:
		return "finalized"
	}
	return fmt.Sprintf("finality(%d)", uint8(f))
}

func ParseFinality(s string) (Finality, error) {
	switch s {
	case "unsafe", "latest":
		return FinalityUnsafe, nil
	case "safe":
		return FinalitySafe, nil
	case "finalized":
		return FinalityFinalized, nil
	}
	return 0, fmt.Errorf("unknown finality %q", s)
}
