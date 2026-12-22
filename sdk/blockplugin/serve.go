package blockplugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// Serve opens REX_PLUGIN_PIPES (or stdin/stdout) and runs the plugin loop
// until shutdown, EOF, or context cancellation.
func Serve(ctx context.Context, cat *Catalog) error {
	pipes, err := OpenPipes()
	if err != nil {
		return err
	}
	defer pipes.Close()
	return ServePipes(ctx, pipes, cat)
}

// ServePipes runs the framed blockplugin IPC loop over the given Pipes.
func ServePipes(ctx context.Context, pipes *Pipes, cat *Catalog) error {
	r := protocol.NewReader(pipes.R)
	w := protocol.NewWriter(pipes.W)

	// Send Hello with our exported creator catalog.
	if err := w.WriteMessage(protocol.RequestHeader{}, protocol.TypeHello, protocol.Hello{
		Version:  protocol.ProtocolVersion,
		Name:     cat.Name,
		PluginV:  cat.Version,
		Creators: cat.descriptors(),
	}); err != nil {
		return err
	}

	rootHost := newHost(w, "")
	var (
		mu     sync.Mutex
		blocks = map[string]Block{}
	)

	defer func() {
		mu.Lock()
		all := make([]Block, 0, len(blocks))
		for id, b := range blocks {
			all = append(all, b)
			delete(blocks, id)
		}
		mu.Unlock()
		for _, b := range all {
			_ = b.Close(ctx, "shutdown")
		}
	}()

	reply := func(reqID uint64, result any, err error) {
		rep := protocol.Reply{}
		if err != nil {
			var pe *protocol.Error
			if errors.As(err, &pe) {
				rep.Error = pe
			} else {
				rep.Error = &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
			}
		} else if result != nil {
			b, merr := json.Marshal(result)
			if merr != nil {
				rep.Error = &protocol.Error{Code: protocol.CodeInternal, Message: merr.Error()}
			} else {
				rep.Result = b
			}
		}
		_ = w.WriteMessage(protocol.RequestHeader{ReplyTo: reqID}, protocol.TypeReply, rep)
	}

	for {
		select {
		case <-ctx.Done():
			_ = w.WriteMessage(protocol.RequestHeader{}, protocol.TypeBye, protocol.Bye{Reason: "canceled"})
			return ctx.Err()
		default:
		}
		env, err := r.ReadEnvelope()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch env.Type {
		case protocol.TypeWelcome:
			var wel protocol.Welcome
			_ = json.Unmarshal(env.Body, &wel)
			rootHost.hostID = wel.HostID
			rootHost.instID = wel.InstanceID
			rootHost.settings = wel.Settings

		case protocol.TypePing:
			_ = w.WriteMessage(protocol.RequestHeader{ReplyTo: env.Header.ID}, protocol.TypeAck, protocol.Ack{ID: env.Header.ID})

		case protocol.TypeShutdown, protocol.TypeBye:
			_ = w.WriteMessage(protocol.RequestHeader{}, protocol.TypeStopping, protocol.Stopping{Reason: "shutdown"})
			return nil

		case protocol.TypeReply:
			rootHost.mu.Lock()
			ch, ok := rootHost.wait[env.Header.ReplyTo]
			rootHost.mu.Unlock()
			if ok {
				ch <- env
			}

		case protocol.TypeBlockCreate:
			var req protocol.BlockCreate
			if err := json.Unmarshal(env.Body, &req); err != nil {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()})
				continue
			}
			fn, ok := cat.factoryForFlavor(req.Flavor)
			if !ok {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "unknown flavor: " + req.Flavor})
				continue
			}
			bh := rootHost.cloneForBlock(req.BlockID)
			blk, err := fn(ctx, bh, req.BlockID, req.Flavor, req.Options)
			if err != nil {
				reply(env.Header.ID, nil, err)
				continue
			}
			mu.Lock()
			blocks[req.BlockID] = blk
			mu.Unlock()
			reply(env.Header.ID, map[string]any{}, nil)

		case protocol.TypeBlockCall:
			var req protocol.BlockCall
			if err := json.Unmarshal(env.Body, &req); err != nil {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()})
				continue
			}
			mu.Lock()
			blk := blocks[req.BlockID]
			mu.Unlock()
			if blk == nil {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "block not found: " + req.BlockID})
				continue
			}
			go func(id uint64, b Block, method string, args json.RawMessage) {
				res, cerr := b.Call(ctx, method, args)
				reply(id, res, cerr)
			}(env.Header.ID, blk, req.Method, req.Args)

		case protocol.TypeBlockAction:
			var req protocol.BlockAction
			if err := json.Unmarshal(env.Body, &req); err != nil {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()})
				continue
			}
			mu.Lock()
			blk := blocks[req.BlockID]
			mu.Unlock()
			if ah, ok := blk.(ActionHandler); ok {
				res, aerr := ah.OnAction(ctx, req.Action, req.Args)
				reply(env.Header.ID, res, aerr)
			} else {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeNotSupported, Message: "block does not handle actions"})
			}

		case protocol.TypeBlockEvent:
			var req protocol.BlockEvent
			if err := json.Unmarshal(env.Body, &req); err != nil {
				continue
			}
			mu.Lock()
			blk := blocks[req.BlockID]
			mu.Unlock()
			if eh, ok := blk.(EventHandler); ok {
				_ = eh.OnEvent(ctx, req.Event, req.Payload)
			}

		case protocol.TypeBlockSnapshot:
			var req protocol.BlockSnapshot
			_ = json.Unmarshal(env.Body, &req)
			mu.Lock()
			blk := blocks[req.BlockID]
			mu.Unlock()
			if sn, ok := blk.(Snapshotter); ok {
				data, serr := sn.Snapshot(ctx)
				reply(env.Header.ID, json.RawMessage(data), serr)
			} else {
				reply(env.Header.ID, map[string]any{}, nil)
			}

		case protocol.TypeBlockRestore:
			var req protocol.BlockRestore
			if err := json.Unmarshal(env.Body, &req); err != nil {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()})
				continue
			}
			fn, ok := cat.factoryForFlavor(req.Flavor)
			if !ok {
				reply(env.Header.ID, nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "unknown flavor: " + req.Flavor})
				continue
			}
			bh := rootHost.cloneForBlock(req.BlockID)
			blk, err := fn(ctx, bh, req.BlockID, req.Flavor, nil)
			if err != nil {
				reply(env.Header.ID, nil, err)
				continue
			}
			if sn, ok := blk.(Snapshotter); ok && len(req.Snapshot) > 0 {
				if rerr := sn.Restore(ctx, req.Snapshot); rerr != nil {
					_ = blk.Close(ctx, "restore_failed")
					reply(env.Header.ID, nil, rerr)
					continue
				}
			}
			mu.Lock()
			blocks[req.BlockID] = blk
			mu.Unlock()
			reply(env.Header.ID, map[string]any{}, nil)

		case protocol.TypeBlockClose:
			var req protocol.BlockClose
			_ = json.Unmarshal(env.Body, &req)
			mu.Lock()
			blk := blocks[req.BlockID]
			delete(blocks, req.BlockID)
			mu.Unlock()
			if blk != nil {
				_ = blk.Close(ctx, req.Reason)
			}
			reply(env.Header.ID, map[string]any{}, nil)
		}
	}
}
