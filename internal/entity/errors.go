package entity

import (
	"errors"
	"fmt"
)

var (
	// ErrSourceInconsistent - источник противоречит сам себе (отстающая нода за
	// балансировщиком, несвязные ответы). Данные не трогаем, шаг повторяем позже
	ErrSourceInconsistent = errors.New("source is inconsistent")
	// ErrDeepReorg - общий предок ниже финализированного блока или дальше
	// допустимой глубины. Автоматически такое не чинится
	ErrDeepReorg = errors.New("reorg deeper than finality bound")
	// ErrFinalityConflict - канонический хеш на финализированной высоте не совпал
	// с сохранённым ниже уже финализированной границы
	ErrFinalityConflict = errors.New("finality conflict")
	// ErrChainIDMismatch - источник или хранилище относятся к другой сети
	ErrChainIDMismatch = errors.New("chain id mismatch")
)

// VerificationError - блок не прошёл проверку. Check - какая именно проверка
type VerificationError struct {
	Block uint64
	Check string
	Want  string
	Got   string
}

func (e *VerificationError) Error() string {
	return fmt.Sprintf("block %d: verification %s failed: want %s, got %s", e.Block, e.Check, e.Want, e.Got)
}
