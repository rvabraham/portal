package server

import "context"

// CallInfo carries caller context for block method invocations.
type CallInfo struct {
	SessionID string
	BlockID   string
	ClientID  string
	PeerUID   *int
	Ticket    func(dataRefID, subprotocol string) (ticket string, expiresInMS uint32, err error)
	OpenItems func(ctx context.Context, req OpenItemsRequest) (OpenItemsResult, error)
}

type ctxKeyCallInfo struct{}

// WithCallInfo attaches caller context to ctx.
func WithCallInfo(ctx context.Context, info CallInfo) context.Context {
	return context.WithValue(ctx, ctxKeyCallInfo{}, info)
}

// CallInfoFromContext extracts caller context if present.
func CallInfoFromContext(ctx context.Context) (CallInfo, bool) {
	info, ok := ctx.Value(ctxKeyCallInfo{}).(CallInfo)
	return info, ok
}
