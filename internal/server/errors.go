package server

import (
	"fmt"
	"net/http"

	"github.com/rvabraham/portal/internal/protocol"
)

// APIError is an error with the wire shape already decided.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return e.Message }

// asResponseError converts any error into a ResponseError, using the
// reference server's status mapping.
func asResponseError(err error) *protocol.ResponseError {
	if api, ok := err.(*APIError); ok {
		return &protocol.ResponseError{Code: api.Code, Message: api.Message, Status: api.Status}
	}
	return &protocol.ResponseError{Code: "internal", Message: err.Error(), Status: http.StatusInternalServerError}
}

// ErrMethodNotFound shapes netapi: no handler for method %q.
func ErrMethodNotFound(method string) error {
	return &APIError{
		Status:  http.StatusNotFound,
		Code:    "method_not_found",
		Message: fmt.Sprintf("netapi: no handler for method %q", method),
	}
}

func errNotFound(msg string) error {
	return &APIError{Status: http.StatusNotFound, Code: "not_found", Message: msg}
}

func errSessionNotFound(id string) error {
	return &APIError{Status: http.StatusNotFound, Code: "session_not_found", Message: fmt.Sprintf("session %s not found", id)}
}

func errBlockNotFound(id string) error {
	return &APIError{Status: http.StatusNotFound, Code: "not_found", Message: fmt.Sprintf("block not found: %s", id)}
}

func errBadRequest(msg string) error {
	return &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

func errConflict(msg string) error {
	return &APIError{Status: http.StatusConflict, Code: "conflict", Message: msg}
}

func errRefused(msg string) error {
	return &APIError{Status: http.StatusForbidden, Code: "refused", Message: msg}
}

func errNotSupported(msg string) error {
	return &APIError{Status: http.StatusNotImplemented, Code: "not_supported", Message: msg}
}

func errInternal(err error) error {
	return &APIError{Status: http.StatusInternalServerError, Code: "internal", Message: err.Error()}
}

func ErrTimeout(msg string) error {
	return &APIError{Status: http.StatusGatewayTimeout, Code: "timeout", Message: msg}
}

func ErrBlockedByDevicePolicy(msg string) error {
	return &APIError{Status: http.StatusForbidden, Code: "blocked_by_device_policy", Message: msg}
}
