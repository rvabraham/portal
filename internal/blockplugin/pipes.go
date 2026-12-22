package blockplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/rvabraham/portal/internal/server"
	sdkproto "github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// DefaultBackoffSchedule is Rex's exact plugin crash restart schedule (2, 2, 4, 8, 16s)
// before transitioning to plugin_failed.
var DefaultBackoffSchedule = []time.Duration{
	2 * time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	16 * time.Second,
}

// framedTransport adapts sdk/blockplugin/protocol framed messages over REX_PLUGIN_PIPES.
type framedTransport struct {
	r      *sdkproto.Reader
	w      *sdkproto.Writer
	closer []io.Closer
	nextID atomic.Uint64
}

func (f *framedTransport) close() {
	for _, c := range f.closer {
		if c != nil {
			_ = c.Close()
		}
	}
}

func helloToPluginMsg(h sdkproto.Hello) PluginMsg {
	msg := PluginMsg{
		Type:    "register",
		Version: h.PluginV,
	}
	if len(h.Creators) > 0 {
		cr := h.Creators[0]
		msg.Creator = cr.Name
		msg.Title = cr.Title
		msg.Desc = cr.Description
		msg.Events = cr.Events
		for _, fl := range cr.Flavors {
			claims := make([]server.OpenClaim, 0, len(fl.Open))
			for _, cl := range fl.Open {
				claims = append(claims, server.OpenClaim{
					Types: cl.Types,
					Rank:  cl.Rank,
					Many:  cl.Many,
				})
			}
			msg.Flavors = append(msg.Flavors, FlavorDecl{
				Name:          fl.Name,
				Flavor:        fl.Flavor,
				Title:         fl.Title,
				Description:   fl.Description,
				OptionsSchema: fl.OptionsSchema,
				UI:            fl.UI,
				Drag:          fl.Drag,
				Drop:          fl.Drop,
				Open:          claims,
			})
		}
		for _, md := range cr.Methods {
			msg.Methods = append(msg.Methods, MethodDecl{
				Name:         md.Name,
				Description:  md.Description,
				InputSchema:  md.InputSchema,
				OutputSchema: md.OutputSchema,
			})
		}
	}
	return msg
}

func (m *Manager) sendFramed(ft *framedTransport, msg HostMsg, waitID uint64) error {
	var msgType string
	var body any
	switch msg.Type {
	case "create_block":
		msgType = sdkproto.TypeBlockCreate
		body = sdkproto.BlockCreate{
			BlockID: msg.BlockID,
			Flavor:  msg.Flavor,
			Options: msg.Options,
		}
	case "call":
		msgType = sdkproto.TypeBlockCall
		body = sdkproto.BlockCall{
			BlockID: msg.BlockID,
			Method:  msg.Method,
			Args:    msg.Args,
		}
	case "event":
		msgType = sdkproto.TypeBlockEvent
		body = sdkproto.BlockEvent{
			BlockID: msg.BlockID,
			Event:   msg.Event,
			Payload: msg.Payload,
		}
	case "close_block":
		msgType = sdkproto.TypeBlockClose
		body = sdkproto.BlockClose{
			BlockID: msg.BlockID,
			Reason:  msg.Reason,
		}
	default:
		return fmt.Errorf("unsupported framed message type %q", msg.Type)
	}
	return ft.w.WriteMessage(sdkproto.RequestHeader{ID: waitID, BlockID: msg.BlockID}, msgType, body)
}

func (m *Manager) handleFramedEnv(mp *managedPlugin, proc *pluginProc, env sdkproto.Envelope) {
	switch env.Type {
	case sdkproto.TypeReply:
		var rep sdkproto.Reply
		_ = json.Unmarshal(env.Body, &rep)
		idStr := fmt.Sprintf("f%d", env.Header.ReplyTo)
		pmsg := PluginMsg{
			ID:     idStr,
			Type:   "reply",
			OK:     rep.Error == nil,
			Result: rep.Result,
		}
		if rep.Error != nil {
			pmsg.Error = rep.Error.Message
			if rep.Error.Code != "" {
				pmsg.ErrorCode = string(rep.Error.Code)
			}
		}
		m.handlePluginMsg(mp, proc, pmsg)

	case sdkproto.TypeBlockEvent:
		var ev sdkproto.BlockEvent
		if json.Unmarshal(env.Body, &ev) != nil {
			return
		}
		var payload any
		if len(ev.Payload) > 0 {
			_ = json.Unmarshal(ev.Payload, &payload)
		}
		m.handlePluginMsg(mp, proc, PluginMsg{
			Type:    "emit_event",
			BlockID: ev.BlockID,
			Event:   ev.Event,
			Payload: payload,
		})

	case sdkproto.TypeTerminalFrame:
		fr, err := sdkproto.NewTerminalFrameReader(env.Body)
		if err != nil {
			return
		}
		data, err := io.ReadAll(fr)
		if err != nil {
			return
		}
		m.handlePluginMsg(mp, proc, PluginMsg{
			Type:    "terminal_output",
			BlockID: fr.BlockID,
			Data:    string(data),
		})

	case sdkproto.TypeBlockFault:
		var flt sdkproto.BlockFault
		if json.Unmarshal(env.Body, &flt) != nil {
			return
		}
		mp.mu.Lock()
		blk := mp.blocks[flt.BlockID]
		mp.mu.Unlock()
		if blk != nil {
			code := flt.ExitCode
			if code == 0 {
				code = 1
			}
			blk.notifyExited(code, flt.Message)
		}

	case sdkproto.TypePing:
		if ft := proc.framed.Load(); ft != nil {
			_ = ft.w.WriteMessage(sdkproto.RequestHeader{ReplyTo: env.Header.ID}, sdkproto.TypeAck, sdkproto.Ack{ID: env.Header.ID})
		}
	}
}

func apiErrFromPlugin(code, msg string) error {
	switch code {
	case "refused":
		return server.ErrRefused(msg)
	case "not_found":
		return server.ErrNotFound(msg)
	case "bad_request":
		return server.ErrBadRequest(msg)
	case "conflict":
		return server.ErrConflict(msg)
	case "not_supported":
		return server.ErrNotSupported(msg)
	default:
		return errors.New(msg)
	}
}
