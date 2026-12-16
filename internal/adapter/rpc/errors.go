package rpc

import (
	"errors"
	"fmt"
	"time"
)

// Class - классификация сбоя запроса: от неё зависит, повторять ли его
type Class string

const (
	ClassRateLimited Class = "rate_limited" // HTTP 429 или JSON-RPC -32005
	ClassServer      Class = "server"       // HTTP 5xx
	ClassTimeout     Class = "timeout"      // истёк таймаут одной попытки
	ClassNetwork     Class = "network"      // обрыв соединения, DNS и т.п.
	ClassClient      Class = "client"       // прочие HTTP 4xx и мусор в ответе: повтор бесполезен
)

// Retryable - имеет ли смысл повторять запрос
func (c Class) Retryable() bool { return c != ClassClient }

var (
	ErrRateLimited = errors.New("rpc: rate limited")
	ErrServer      = errors.New("rpc: server error")
	ErrTimeout     = errors.New("rpc: timeout")
	ErrNetwork     = errors.New("rpc: network error")
	ErrClient      = errors.New("rpc: client error")
)

var classSentinel = map[Class]error{
	ClassRateLimited: ErrRateLimited,
	ClassServer:      ErrServer,
	ClassTimeout:     ErrTimeout,
	ClassNetwork:     ErrNetwork,
	ClassClient:      ErrClient,
}

// Error - сбой транспортного уровня (не ошибка JSON-RPC метода)
type Error struct {
	Class  Class
	Status int // HTTP-статус, 0 если ответа не было
	// RetryAfter - значение заголовка Retry-After, 0 если не задано
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("rpc: %s (http %d): %v", e.Class, e.Status, e.Err)
	}
	return fmt.Sprintf("rpc: %s: %v", e.Class, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Is позволяет сравнивать с ErrRateLimited, ErrServer и т.д.
func (e *Error) Is(target error) bool { return target == classSentinel[e.Class] }

// RPCError - ошибка, которую вернул сам метод JSON-RPC
type RPCError struct {
	Code    int
	Message string
	Data    any
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// ClassOf возвращает класс сбоя или пустую строку, если err не транспортный
func ClassOf(err error) Class {
	var e *Error
	if errors.As(err, &e) {
		return e.Class
	}
	return ""
}

// ErrNoResponse - в ответе на батч нет элемента с нужным id
var ErrNoResponse = errors.New("rpc: no response for request in batch")

// кодовое значение «limit exceeded» у большинства провайдеров
const codeLimitExceeded = -32005
