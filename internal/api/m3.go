package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/rvabraham/portal/internal/blockplugin"
	"github.com/rvabraham/portal/internal/keymap"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

var promptSeq atomic.Uint64

// SetConfigManager attaches the server's Lua ConfigManager to the router.
func (r *Router) SetConfigManager(mgr *lua.ConfigManager) {
	r.cfgMgr = mgr
}

// SetPluginManager attaches the server's block plugin Manager to the router.
func (r *Router) SetPluginManager(mgr *blockplugin.Manager) {
	r.plugMgr = mgr
}

// SyncCreatorActions feeds every registered block creator's methods, action
// metadata, and default keys into cfgMgr so keymap validation and hashing cover
// built-in and plugin block types. Emits keymap_changed without bumping
// generation when block types change the hash (API rev 69).
func (r *Router) SyncCreatorActions(srv *server.Server) {
	if r.cfgMgr == nil || srv == nil {
		return
	}
	type schemaActionEntry struct {
		Name        string `json:"name"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Category    string `json:"category"`
		Keywords    string `json:"keywords"`
		Repeats     bool   `json:"repeats"`
	}
	type schemaMethod struct {
		Description string              `json:"description"`
		InputSchema json.RawMessage     `json:"input_schema"`
		Action      *schemaActionEntry  `json:"action"`
		Actions     []schemaActionEntry `json:"actions"`
	}
	type schemaKey struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Args   json.RawMessage `json:"args"`
		Title  string          `json:"title"`
	}
	type schemaAPI struct {
		Methods map[string]schemaMethod `json:"methods"`
		Keys    []schemaKey             `json:"keys"`
	}
	schemaByCreator := map[string]schemaAPI{}
	if crs, err := schema.Creators(); err == nil {
		for _, c := range crs {
			var api schemaAPI
			if len(c.API) > 0 && json.Unmarshal(c.API, &api) == nil {
				schemaByCreator[c.Name] = api
			}
		}
	}

	var specs []keymap.ActionSpec
	for _, cname := range srv.Registry().Names() {
		cr, ok := srv.Registry().Creator(cname)
		if !ok {
			continue
		}
		capi := cr.API()
		sapi, hasSchema := schemaByCreator[cname]
		keysByAction := map[string][]keymap.ActionKey{}
		for _, k := range capi.Keys {
			keysByAction[k.Action] = append(keysByAction[k.Action], keymap.ActionKey{
				Key:   k.Key,
				Args:  k.Args,
				Title: k.Title,
			})
		}
		if hasSchema && len(keysByAction) == 0 {
			for _, k := range sapi.Keys {
				keysByAction[k.Action] = append(keysByAction[k.Action], keymap.ActionKey{
					Key:   k.Key,
					Args:  k.Args,
					Title: k.Title,
				})
			}
		}
		seen := map[string]bool{}
		for _, md := range capi.Methods {
			seen[md.Name] = true
			spec := keymap.ActionSpec{
				Name:        md.Invoke,
				Kind:        "block",
				Description: md.Description,
				Args:        md.ArgsSchema,
			}
			if hasSchema {
				if sm, ok := sapi.Methods[md.Name]; ok {
					if sm.Description != "" {
						spec.Description = sm.Description
					}
					if len(sm.InputSchema) > 0 {
						spec.Args = sm.InputSchema
					}
					if len(sm.Actions) > 0 {
						a := sm.Actions[0]
						spec.Title = a.Title
						if a.Description != "" {
							spec.Description = a.Description
						}
						spec.Category = a.Category
						spec.Keywords = a.Keywords
						spec.Repeats = a.Repeats
						spec.Args = nil
						spec.BlockType = cname
					} else if sm.Action != nil {
						spec.BlockType = cname
					}
				} else if md.Action != nil {
					spec.Title = md.Action.Title
					if md.Action.Description != "" {
						spec.Description = md.Action.Description
					}
					spec.Category = md.Action.Category
					spec.Keywords = md.Action.Keywords
					spec.Repeats = md.Action.Repeats
					spec.BlockType = cname
				}
			} else if md.Action != nil {
				spec.Title = md.Action.Title
				if md.Action.Description != "" {
					spec.Description = md.Action.Description
				}
				spec.Category = md.Action.Category
				spec.Keywords = md.Action.Keywords
				spec.Repeats = md.Action.Repeats
				spec.BlockType = cname
			}
			if ks := keysByAction[md.Name]; len(ks) > 0 {
				spec.Keys = ks
				if spec.BlockType == "" {
					spec.BlockType = cname
				}
			}
			specs = append(specs, spec)
		}
		if hasSchema {
			var extraNames []string
			for mname := range sapi.Methods {
				if !seen[mname] {
					extraNames = append(extraNames, mname)
				}
			}
			sort.Strings(extraNames)
			for _, mname := range extraNames {
				sm := sapi.Methods[mname]
				spec := keymap.ActionSpec{
					Name:        cname + "." + mname,
					Kind:        "block",
					Description: sm.Description,
					Args:        sm.InputSchema,
				}
				if len(sm.Actions) > 0 {
					a := sm.Actions[0]
					spec.Title = a.Title
					if a.Description != "" {
						spec.Description = a.Description
					}
					spec.Category = a.Category
					spec.Keywords = a.Keywords
					spec.Repeats = a.Repeats
					spec.Args = nil
					spec.BlockType = cname
				} else if sm.Action != nil {
					spec.BlockType = cname
				}
				if ks := keysByAction[mname]; len(ks) > 0 {
					spec.Keys = ks
					if spec.BlockType == "" {
						spec.BlockType = cname
					}
				}
				specs = append(specs, spec)
			}
		}
	}
	changed, gen, hash := r.cfgMgr.SetCreatorActions(specs)
	if changed {
		srv.EmitControlEvent(map[string]any{
			"type":        "keymap_changed",
			"generation":  gen,
			"hash":        hash,
			"instance_id": srv.InstanceID(),
		}, false)
	}
}

func (r *Router) handleM3(ctx context.Context, srv *server.Server, conn *server.Conn, method string, payload []byte) (any, bool, error) {
	switch method {
	case "server.config_reload":
		if r.cfgMgr == nil {
			return map[string]any{"generation": 1, "hash": "", "exists": false, "diagnostics": []any{}}, true, nil
		}
		gen, hash, diags, err := r.cfgMgr.Reload()
		if r.plugMgr != nil {
			r.plugMgr.Sync(r.cfgMgr.ActivePlugins())
			r.SyncCreatorActions(srv)
		}
		srv.EmitControlEvent(map[string]any{
			"type":        "keymap_changed",
			"generation":  gen,
			"hash":        hash,
			"instance_id": srv.InstanceID(),
		}, false)
		out := map[string]any{
			"generation":  gen,
			"hash":        hash,
			"diagnostics": diags,
		}
		if diags == nil {
			out["diagnostics"] = []keymap.Diagnostic{}
		}
		if err != nil {
			out["error"] = err.Error()
		}
		return out, true, nil

	case "server.plugin_restart":
		var in struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if in.Name == "" {
			return nil, true, server.ErrBadRequest("input: validating: name is required")
		}
		if r.plugMgr == nil {
			return nil, true, server.ErrNotFound("plugins_not_running")
		}
		if err := r.plugMgr.Restart(in.Name); err != nil {
			switch {
			case errors.Is(err, blockplugin.ErrPluginNotFound):
				return nil, true, server.ErrNotFound("plugin_not_found: " + in.Name)
			case errors.Is(err, blockplugin.ErrPluginDisabled):
				return nil, true, server.ErrConflict("plugin_disabled: " + in.Name)
			case errors.Is(err, blockplugin.ErrPluginsNotRun):
				return nil, true, server.ErrConflict("plugins_not_running")
			default:
				return nil, true, err
			}
		}
		r.SyncCreatorActions(srv)
		return map[string]any{"name": in.Name, "restarted": true}, true, nil

	case "client.keymap":
		if r.cfgMgr == nil {
			gen, hash := srv.Status().Config.Generation, srv.Status().Config.Hash
			return map[string]any{
				"bindings":    []any{},
				"diagnostics": []any{},
				"config": map[string]any{
					"path":        lua.DefaultConfigPath(),
					"exists":      false,
					"generation":  gen,
					"instance_id": srv.InstanceID(),
					"hash":        hash,
				},
			}, true, nil
		}
		var req lua.KeymapRequest
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
			}
		}
		// A server ignores block_type supplied in client.keymap requests.
		for i := range req.Defaults {
			for j := range req.Defaults[i].Bindings {
				req.Defaults[i].Bindings[j].BlockType = ""
			}
		}
		for i := range req.Overrides {
			for j := range req.Overrides[i].Bindings {
				req.Overrides[i].Bindings[j].BlockType = ""
			}
		}
		r.SyncCreatorActions(srv)
		res, err := r.cfgMgr.Keymap(conn.ClientID(), req)
		if err != nil {
			return nil, true, server.ErrBadRequest(err.Error())
		}
		if conn != nil && conn.APIRevision() > 0 && conn.APIRevision() < 69 {
			res = filterKeymapForRev68(res)
		}
		return res, true, nil

	case "client.set_script":
		if r.cfgMgr == nil {
			return nil, true, server.ErrConflict("lua config manager not initialized")
		}
		var in struct {
			Scripts []lua.ClientScriptSource `json:"scripts"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		bindings, diags, err := r.cfgMgr.SetClientScripts(conn.ClientID(), in.Scripts)
		if err != nil {
			return map[string]any{
				"bindings":    bindings,
				"diagnostics": diags,
				"error":       err.Error(),
			}, true, nil
		}
		if bindings == nil {
			bindings = []string{}
		}
		if diags == nil {
			diags = []keymap.Diagnostic{}
		}
		gen, hash := r.cfgMgr.Status()
		srv.EnqueueClientEvent(conn.ClientID(), map[string]any{
			"type":        "keymap_changed",
			"generation":  gen,
			"hash":        hash,
			"instance_id": srv.InstanceID(),
		})
		return map[string]any{
			"bindings":    bindings,
			"diagnostics": diags,
		}, true, nil

	case "client.action":
		var in struct {
			Action    string         `json:"action"`
			Name      string         `json:"name"`
			Args      map[string]any `json:"args"`
			SessionID string         `json:"session_id"`
			BlockID   string         `json:"block_id"`
			ClientID  string         `json:"client_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		actName := in.Action
		if actName == "" {
			actName = in.Name
		}
		if actName == "" {
			return nil, true, server.ErrBadRequest("input: validating: action is required")
		}
		targetClient := in.ClientID
		if targetClient == "" {
			targetClient = conn.ClientID()
		}
		if r.cfgMgr != nil {
			res, found, err := r.cfgMgr.RunAction(actName, lua.CallContext{
				SessionID: in.SessionID,
				BlockID:   in.BlockID,
				ClientID:  targetClient,
				Origin:    "api",
			}, in.Args)
			if found {
				if err != nil {
					return nil, true, err
				}
				return map[string]any{"handled": true, "result": res}, true, nil
			}
		}
		sent := srv.EnqueueClientEvent(targetClient, map[string]any{
			"type":   "client_perform_requested",
			"action": actName,
			"args":   in.Args,
		})
		if !sent {
			return nil, true, server.ErrNotFound("no live client for action: " + actName)
		}
		return map[string]any{"handled": true}, true, nil

	case "client.key":
		var in struct {
			Key       json.RawMessage `json:"key"`
			Prefix    []string        `json:"prefix"`
			SessionID string          `json:"session_id"`
			BlockID   string          `json:"block_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if len(in.Key) == 0 {
			return nil, true, server.ErrBadRequest("input: validating: key is required")
		}
		var keyStr string
		var keyObj struct {
			Key    string `json:"key"`
			Mods   string `json:"mods"`
			Text   string `json:"text"`
			Action string `json:"action"`
		}
		var isObject bool
		if err := json.Unmarshal(in.Key, &keyStr); err != nil {
			if oerr := json.Unmarshal(in.Key, &keyObj); oerr != nil {
				return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
			}
			isObject = true
			if keyObj.Action == "release" {
				return map[string]any{"handled": false}, true, nil
			}
			if keyObj.Key != "" {
				keyStr = keyObj.Key
				if keyObj.Mods != "" {
					keyStr = keyObj.Mods + "+" + keyObj.Key
				}
			}
		}
		if keyStr == "" && !isObject {
			return nil, true, server.ErrBadRequest("input: validating: key is required")
		}
		if r.cfgMgr != nil && keyStr != "" {
			norm, ok := keymap.TryNormalizeChord(keyStr)
			cands := []string{keyStr}
			if ok && norm != keyStr {
				cands = append(cands, norm)
			}
			// Bypass Lua key functions on an exact block_type binding match so the
			// block handles the key directly (API rev 69).
			bypassLua := false
			if in.SessionID != "" && in.BlockID != "" {
				if sess, ok := srv.SessionByID(in.SessionID); ok {
					if blk, ok := srv.BlockByID(sess, in.BlockID); ok {
						bypassLua = r.cfgMgr.IsBlockTypeActionKey(conn.ClientID(), blk.CreatorName, cands)
					}
				}
			}
			if !bypassLua {
				handled, derr := r.cfgMgr.DispatchKey(lua.CallContext{
					SessionID: in.SessionID,
					BlockID:   in.BlockID,
					ClientID:  conn.ClientID(),
					Origin:    "key",
				}, in.Prefix, cands)
				if derr != nil {
					return nil, true, derr
				}
				if handled {
					return map[string]any{"handled": true}, true, nil
				}
			}
		}
		if isObject && in.SessionID != "" && in.BlockID != "" {
			if sess, ok := srv.SessionByID(in.SessionID); ok {
				var part map[string]any
				if keyObj.Text != "" {
					part = map[string]any{"text": keyObj.Text}
				} else if keyObj.Key != "" {
					k := keyObj.Key
					if keyObj.Mods != "" {
						k = keyObj.Mods + "+" + k
					}
					part = map[string]any{"key": k}
				}
				if part != nil {
					args, _ := json.Marshal(map[string]any{"parts": []map[string]any{part}})
					if _, err := srv.CallBlockMethod(server.WithCallInfo(ctx, r.callInfoFor(srv, conn, sess, in.BlockID)), sess, in.BlockID, "input", args); err == nil {
						return map[string]any{"handled": true}, true, nil
					}
				}
			}
		}
		return map[string]any{"handled": false}, true, nil
	}
	return nil, false, nil
}

// ServerLuaHost adapts an in-process *server.Server and *Router to lua.Host.
type ServerLuaHost struct {
	srv    *server.Server
	router *Router
	logFn  func(level, source, msg string)
}

// NewServerLuaHost creates a lua.Host backed directly by srv and router.
func NewServerLuaHost(srv *server.Server, router *Router, logFn func(level, source, msg string)) *ServerLuaHost {
	return &ServerLuaHost{srv: srv, router: router, logFn: logFn}
}

func (h *ServerLuaHost) Call(ctx context.Context, method string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return h.router.Handle(ctx, h.srv, nil, method, b)
}

func (h *ServerLuaHost) QueueClientAction(clientID, action string, args map[string]any) error {
	if clientID == "" {
		return errors.New("no client")
	}
	sent := h.srv.EnqueueClientEvent(clientID, map[string]any{
		"type":   "client_perform_requested",
		"action": action,
		"args":   args,
	})
	if !sent {
		return fmt.Errorf("client %q not connected", clientID)
	}
	return nil
}

func (h *ServerLuaHost) Prompt(ctx context.Context, kind string, opts map[string]any) (any, string, string) {
	id := fmt.Sprintf("prompt-%d", promptSeq.Add(1))
	h.srv.EmitControlEvent(map[string]any{
		"type": "client_prompt_requested",
		"id":   id,
		"kind": kind,
		"opts": opts,
	}, true)
	return nil, "no_client", "no interactive client answered prompt"
}

func (h *ServerLuaHost) ExecSession(ctx context.Context, sessionID string, argv []string, opts map[string]any) (any, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if cwd, ok := opts["cwd"].(string); ok && cwd != "" {
		cmd.Dir = cwd
	}
	out, err := cmd.Output()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			return nil, err
		}
	}
	return map[string]any{"code": code, "stdout": string(out), "stderr": ""}, nil
}

func (h *ServerLuaHost) Log(level, source, msg string) {
	if h.logFn != nil {
		h.logFn(level, source, msg)
	}
}

func (h *ServerLuaHost) Servers() []string { return []string{"local"} }

func (h *ServerLuaHost) CallServer(ctx context.Context, label, method string, args map[string]any) (any, error) {
	if label != "" && label != "local" {
		return nil, fmt.Errorf("unknown server %q", label)
	}
	return h.Call(ctx, method, args)
}

func (h *ServerLuaHost) ResolveBlock(ctx context.Context, sessionID, target string) (string, string, string, error) {
	if target == "" {
		if sessionID == "" {
			sessions := h.srv.SessionList()
			if len(sessions) > 0 {
				sessionID = sessions[0].ID
			}
		}
		if sess, ok := h.srv.SessionByID(sessionID); ok {
			bid := h.srv.FocusedBlockID(sess)
			if bid != "" {
				if blk, ok := sess.Blocks[bid]; ok {
					return bid, sessionID, blk.CreatorName, nil
				}
			}
		}
		return "", "", "", errors.New("no focused block")
	}
	// Match full block ID across all sessions or within sessionID.
	if strings.HasPrefix(target, "block:") {
		if sess, blk, ok := h.srv.FindBlock(target); ok {
			return blk.ID, sess.ID, blk.CreatorName, nil
		}
	}
	if sess, ok := h.srv.SessionByID(sessionID); ok {
		for _, blk := range sess.Blocks {
			if strings.EqualFold(blk.Label, target) || strings.HasSuffix(blk.ID, target) {
				return blk.ID, sess.ID, blk.CreatorName, nil
			}
		}
	}
	return "", "", "", fmt.Errorf("block %q not found", target)
}

// filterKeymapForRev68 hides API rev 69 fields (actions[].keys, bindings[].block_type)
// and rewrites block_type keys into the legacy chord format, omitting any key that
// cannot be represented in it.
func filterKeymapForRev68(in *keymap.Result) *keymap.Result {
	out := *in
	if len(in.Actions) > 0 {
		acts := make([]keymap.ActionSpec, len(in.Actions))
		for i, a := range in.Actions {
			a.Keys = nil
			acts[i] = a
		}
		out.Actions = acts
	}
	if len(in.Bindings) > 0 {
		binds := make([]keymap.Binding, 0, len(in.Bindings))
		for _, b := range in.Bindings {
			if b.BlockType != "" {
				b.BlockType = ""
				if len(b.Keys) == 1 {
					lk, ok := keymap.LegacyKeyFromBlockType(b.Keys[0])
					if !ok {
						continue
					}
					b.Keys = []string{lk}
				}
			}
			binds = append(binds, b)
		}
		out.Bindings = binds
	}
	return &out
}
