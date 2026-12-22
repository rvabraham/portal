package protocol

import "fmt"

// Code identifies a structured plugin protocol error code.
type Code string

const (
	CodeBadRequest   Code = "bad_request"
	CodeNotFound     Code = "not_found"
	CodeConflict     Code = "conflict"
	CodeRefused      Code = "refused"
	CodeNotSupported Code = "not_supported"
	CodeTimeout      Code = "timeout"
	CodeCanceled     Code = "canceled"
	CodeInternal     Code = "internal"
)

// Error is the wire representation of a structured RPC error.
type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// BadMessageError reports a malformed or unexpected protocol frame.
type BadMessageError struct {
	Message string
	Err     error
}

func (e *BadMessageError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("bad plugin message: %s: %v", e.Message, e.Err)
	}
	return "bad plugin message: " + e.Message
}

func (e *BadMessageError) Unwrap() error { return e.Err }
