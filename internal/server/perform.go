package server

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ClientCallReply carries the answer to a client_perform_requested call.
type ClientCallReply struct {
	Result any
	Err    error
}

type pendingCallStore struct {
	mu    sync.Mutex
	calls map[string]chan ClientCallReply
}

func newPendingCallStore() *pendingCallStore {
	return &pendingCallStore{calls: map[string]chan ClientCallReply{}}
}

// PerformClientAction sends client_perform_requested to targetClientID and
// waits for a matching client.reply (or ctx timeout).
func (s *Server) PerformClientAction(ctx context.Context, targetClientID, action string, args map[string]any, origin, sessionID string) (any, error) {
	if targetClientID == "" {
		return nil, ErrBadRequest("input: validating: client_id is required")
	}
	if action == "" {
		return nil, ErrBadRequest("input: validating: action is required")
	}
	if _, ok := s.ClientRecordByID(targetClientID); !ok {
		return nil, ErrNotFound(fmt.Sprintf("client %s not found", targetClientID))
	}
	callID := newUUID()
	ch := make(chan ClientCallReply, 1)

	s.mu.Lock()
	if s.pendingCalls == nil {
		s.pendingCalls = newPendingCallStore()
	}
	store := s.pendingCalls
	s.mu.Unlock()

	store.mu.Lock()
	store.calls[callID] = ch
	store.mu.Unlock()
	defer func() {
		store.mu.Lock()
		delete(store.calls, callID)
		store.mu.Unlock()
	}()

	ev := map[string]any{
		"type":    "client_perform_requested",
		"call_id": callID,
		"action":  action,
	}
	if args != nil {
		ev["args"] = args
	}
	if origin != "" {
		ev["origin"] = origin
	}
	if sessionID != "" {
		ev["session_id"] = sessionID
	}
	if !s.EnqueueClientEvent(targetClientID, ev) {
		return nil, ErrNotFound(fmt.Sprintf("client %s is not connected", targetClientID))
	}

	waitCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	select {
	case rep := <-ch:
		return rep.Result, rep.Err
	case <-waitCtx.Done():
		return nil, ErrTimeout("client action timed out waiting for reply")
	}
}

// ResolveClientReply resolves a pending client.perform / client.call / prompt by callID.
func (s *Server) ResolveClientReply(callID string, result any, errCode, errMsg string) error {
	if callID == "" {
		return ErrBadRequest("input: validating: call_id is required")
	}
	s.mu.Lock()
	store := s.pendingCalls
	s.mu.Unlock()
	if store == nil {
		return ErrNotFound("unknown call_id: " + callID)
	}
	store.mu.Lock()
	ch, ok := store.calls[callID]
	if ok {
		delete(store.calls, callID)
	}
	store.mu.Unlock()
	if !ok {
		return ErrNotFound("unknown call_id: " + callID)
	}
	var err error
	if errCode != "" || errMsg != "" {
		msg := errMsg
		if msg == "" {
			msg = errCode
		}
		err = &APIError{Code: errCode, Message: msg, Status: errorStatus(errCode)}
	}
	select {
	case ch <- ClientCallReply{Result: result, Err: err}:
	default:
	}
	return nil
}

func errorStatus(code string) int {
	switch code {
	case "bad_request":
		return 400
	case "refused":
		return 403
	case "not_found", "session_not_found", "method_not_found":
		return 404
	case "conflict":
		return 409
	case "timeout":
		return 504
	default:
		return 500
	}
}
