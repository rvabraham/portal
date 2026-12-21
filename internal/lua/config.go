package lua

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/rvabraham/portal/internal/keymap"
	"github.com/rvabraham/portal/internal/restore"
)

// DefaultConfigPath returns `$REX_CONFIG`, else `$XDG_CONFIG_HOME/portal/init.lua`,
// else `~/.config/portal/init.lua`.
func DefaultConfigPath() string {
	if v := os.Getenv("REX_CONFIG"); v != "" {
		return v
	}
	return restore.DefaultConfigPath()
}

// ConfigManager owns the server's loaded init.lua state, per-client script layers,
// keymap merging, live reload, and reload/check diagnostics.
type ConfigManager struct {
	mu             sync.RWMutex
	path           string
	instanceID     string
	host           Host
	creatorActions []keymap.ActionSpec

	generation    int
	exists        bool
	hash          string
	active        *Runtime
	lastGood      *Runtime
	diagnostics   []keymap.Diagnostic
	clientScripts map[string]*Runtime
	clientActions map[string][]keymap.ActionSpec

	onReload func(gen int, hash string, plugins []PluginDecl, settings []SettingRecord)
}

// NewConfigManager creates a ConfigManager for path.
func NewConfigManager(path, instanceID string, host Host) *ConfigManager {
	if path == "" {
		path = DefaultConfigPath()
	}
	return &ConfigManager{
		path:          path,
		instanceID:    instanceID,
		host:          host,
		clientScripts: map[string]*Runtime{},
		clientActions: map[string][]keymap.ActionSpec{},
	}
}

// SetReloadCallback installs a hook fired after every config load/reload.
func (m *ConfigManager) SetReloadCallback(fn func(gen int, hash string, plugins []PluginDecl, settings []SettingRecord)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onReload = fn
}

// SetCreatorActions records block-creator methods/actions for keymap validation and listing.
func (m *ConfigManager) SetCreatorActions(actions []keymap.ActionSpec) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creatorActions = append([]keymap.ActionSpec(nil), actions...)
}

// Status returns generation and hash for server.status.
func (m *ConfigManager) Status() (generation int, hash string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.generation == 0 {
		return 1, ""
	}
	return m.generation, m.hash
}

// Reload loads (or reloads) init.lua. On fatal Lua error, the previous working
// runtime stays active while generation still increments per server.config_reload schema.
func (m *ConfigManager) Reload() (gen int, hash string, diags []keymap.Diagnostic, err error) {
	m.mu.Lock()
	m.generation++
	gen = m.generation
	path := m.path
	host := m.host
	cb := m.onReload
	m.mu.Unlock()

	_, statErr := os.Stat(path)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			m.mu.Lock()
			m.exists = false
			m.hash = ""
			m.diagnostics = nil
			if m.active != nil {
				m.active.Close()
				m.active = nil
				m.lastGood = nil
			}
			m.mu.Unlock()
			if cb != nil {
				cb(gen, "", nil, nil)
			}
			return gen, "", nil, nil
		}
		d := keymap.Diagnostic{Severity: "error", Source: filepath.Base(path), Message: statErr.Error()}
		m.mu.Lock()
		m.diagnostics = []keymap.Diagnostic{d}
		hash = m.hash
		m.mu.Unlock()
		return gen, hash, []keymap.Diagnostic{d}, statErr
	}

	rt := NewRuntime(RuntimeOptions{
		Mode:      ModeConfig,
		Host:      host,
		EntryPath: path,
		BaseDir:   filepath.Dir(path),
	})
	_, loadErr := rt.LoadFile(path)
	if loadErr != nil {
		d := keymap.Diagnostic{Severity: "error", Source: filepath.Base(path), Message: loadErr.Error()}
		diags = append([]keymap.Diagnostic{d}, rt.Diagnostics...)
		rt.Close()
		m.mu.Lock()
		m.exists = true
		m.diagnostics = diags
		hash = m.hash
		m.mu.Unlock()
		return gen, hash, diags, loadErr
	}

	layer := rt.KeymapLayer("config")
	merged, mErr := keymap.Merge([]keymap.Layer{layer}, nil, rt.ActionSpecs())
	newHash := ""
	if mErr == nil {
		newHash = merged.Config.Hash
	} else {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d", gen)))
		newHash = hex.EncodeToString(sum[:])
	}
	diags = append([]keymap.Diagnostic(nil), rt.Diagnostics...)

	m.mu.Lock()
	old := m.active
	m.exists = true
	m.active = rt
	m.lastGood = rt
	m.hash = newHash
	m.diagnostics = diags
	plugins := append([]PluginDecl(nil), rt.Plugins...)
	settings := append([]SettingRecord(nil), rt.Settings...)
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if cb != nil {
		cb(gen, newHash, plugins, settings)
	}
	return gen, newHash, diags, nil
}

// CheckResult holds the output of `Check(path)`.
type CheckResult struct {
	Path        string
	Exists      bool
	Bindings    int
	Removals    int
	Modes       int
	Actions     int
	Settings    int
	Plugins     int
	Diagnostics []keymap.Diagnostic
	Formatted   string
	HasErrors   bool
}

// Check validates a config file (defaulting to m.path) without changing live state.
func (m *ConfigManager) Check(path string) *CheckResult {
	if path == "" {
		path = m.path
	}
	res := &CheckResult{Path: path}
	_, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			res.Exists = false
			res.Formatted = restore.FormatConfigCheck(restore.ConfigCheckOptions{
				ConfigPath: path,
				Exists:     false,
				Rules:      restore.BuiltinRules(),
			})
			return res
		}
		res.HasErrors = true
		res.Diagnostics = []keymap.Diagnostic{{Severity: "error", Source: filepath.Base(path), Message: err.Error()}}
		return res
	}
	res.Exists = true
	rt := NewRuntime(RuntimeOptions{
		Mode:      ModeConfig,
		EntryPath: path,
		BaseDir:   filepath.Dir(path),
	})
	defer rt.Close()
	if _, loadErr := rt.LoadFile(path); loadErr != nil {
		res.HasErrors = true
		res.Diagnostics = append(res.Diagnostics, keymap.Diagnostic{Severity: "error", Source: filepath.Base(path), Message: loadErr.Error()})
	}
	res.Diagnostics = append(res.Diagnostics, rt.Diagnostics...)
	for _, d := range res.Diagnostics {
		if d.Severity == "error" {
			res.HasErrors = true
		}
	}
	res.Bindings = len(rt.Bindings)
	res.Removals = len(rt.Removals)
	res.Modes = len(rt.Modes)
	res.Actions = len(rt.Actions)
	res.Settings = len(rt.Settings)
	res.Plugins = len(rt.Plugins)
	res.Formatted = restore.FormatConfigCheck(restore.ConfigCheckOptions{
		ConfigPath: path,
		Exists:     true,
		Bindings:   res.Bindings,
		Removals:   res.Removals,
		Modes:      res.Modes,
		Actions:    res.Actions,
		Settings:   res.Settings,
		Rules:      restore.BuiltinRules(),
		Plugins:    res.Plugins,
	})
	return res
}

// ClientScriptSource is one entry passed to `client.set_script`.
type ClientScriptSource struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// SetClientScripts loads scripts for clientID, replacing previous scripts.
func (m *ConfigManager) SetClientScripts(clientID string, scripts []ClientScriptSource) (bindings []string, diags []keymap.Diagnostic, err error) {
	if len(scripts) == 0 {
		m.mu.Lock()
		if old := m.clientScripts[clientID]; old != nil {
			old.Close()
			delete(m.clientScripts, clientID)
		}
		m.mu.Unlock()
		return []string{}, []keymap.Diagnostic{}, nil
	}
	rt := NewRuntime(RuntimeOptions{
		Mode: ModeClientScript,
		Host: m.host,
	})
	for i, sc := range scripts {
		name := sc.Name
		if name == "" {
			name = fmt.Sprintf("script-%d.lua", i+1)
		}
		if _, loadErr := rt.LoadString(sc.Source, name); loadErr != nil {
			diags = append(rt.Diagnostics, keymap.Diagnostic{Severity: "error", Source: name, Message: loadErr.Error()})
			rt.Close()
			return nil, diags, loadErr
		}
	}
	for _, b := range rt.Bindings {
		bindings = append(bindings, b.Key)
	}
	diags = append([]keymap.Diagnostic(nil), rt.Diagnostics...)
	m.mu.Lock()
	if old := m.clientScripts[clientID]; old != nil {
		old.Close()
	}
	m.clientScripts[clientID] = rt
	m.mu.Unlock()
	return bindings, diags, nil
}

// KeymapRequest is the decoded input of `client.keymap`.
type KeymapRequest struct {
	Actions       []keymap.ActionSpec `json:"actions"`
	ServerActions string              `json:"server_actions"`
	Defaults      []keymap.Layer      `json:"defaults"`
	Overrides     []keymap.Layer      `json:"overrides"`
}

// Keymap computes the merged keymap for clientID.
func (m *ConfigManager) Keymap(clientID string, req KeymapRequest) (*keymap.Result, error) {
	if err := keymap.ValidateLayerNames(req.Defaults, req.Overrides); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if len(req.Actions) > 0 {
		m.clientActions[clientID] = append([]keymap.ActionSpec(nil), req.Actions...)
	}
	cfgRT := m.active
	cliRT := m.clientScripts[clientID]
	creatorActs := append([]keymap.ActionSpec(nil), m.creatorActions...)
	gen := m.generation
	if gen == 0 {
		gen = 1
	}
	exists := m.exists
	hash := m.hash
	path := m.path
	instanceID := m.instanceID
	cfgDiags := append([]keymap.Diagnostic(nil), m.diagnostics...)
	m.mu.Unlock()

	var layers []keymap.Layer
	for _, l := range req.Defaults {
		l.IsDefaults = true
		layers = append(layers, l)
	}
	var serverActs []keymap.ActionSpec
	var configActs []keymap.ActionSpec
	if cfgRT != nil {
		layers = append(layers, cfgRT.KeymapLayer("config"))
		configActs = cfgRT.ActionSpecs()
		serverActs = append(serverActs, configActs...)
	}
	if cliRT != nil {
		layers = append(layers, cliRT.KeymapLayer("client_script"))
		serverActs = append(serverActs, cliRT.ActionSpecs()...)
	}
	layers = append(layers, req.Overrides...)
	serverActs = append(serverActs, creatorActs...)

	res, err := keymap.Merge(layers, req.Actions, serverActs)
	if err != nil {
		return nil, err
	}
	res.Diagnostics = append(cfgDiags, res.Diagnostics...)
	if cliRT != nil {
		res.Diagnostics = append(res.Diagnostics, cliRT.Diagnostics...)
	}
	switch req.ServerActions {
	case "none":
		res.Actions = nil
	case "configured":
		res.Actions = configActs
	default:
		res.Actions = serverActs
	}
	if hash == "" {
		hash = res.Config.Hash
		if !exists {
			hash = ""
		}
	}
	res.Config = keymap.ConfigInfo{
		Path:       path,
		Exists:     exists,
		Generation: gen,
		InstanceID: instanceID,
		Hash:       hash,
	}
	return res, nil
}

// RunAction executes a configured Lua action for clientID.
func (m *ConfigManager) RunAction(name string, ctx CallContext, args map[string]any) (any, bool, error) {
	m.mu.RLock()
	cfgRT := m.active
	cliRT := m.clientScripts[ctx.ClientID]
	m.mu.RUnlock()

	if cliRT != nil {
		if _, ok := cliRT.Actions[name]; ok {
			res, err := cliRT.RunAction(name, ctx, args)
			return res, true, err
		}
	}
	if cfgRT != nil {
		if _, ok := cfgRT.Actions[name]; ok {
			res, err := cfgRT.RunAction(name, ctx, args)
			return res, true, err
		}
	}
	return nil, false, nil
}

// DispatchKey dispatches a key event to client script function bindings, then init.lua.
func (m *ConfigManager) DispatchKey(ctx CallContext, prefix, candidates []string) (bool, error) {
	m.mu.RLock()
	cliRT := m.clientScripts[ctx.ClientID]
	cfgRT := m.active
	m.mu.RUnlock()
	if cliRT != nil {
		handled, err := cliRT.DispatchKeyFn(ctx, prefix, candidates)
		if handled || err != nil {
			return handled, err
		}
	}
	if cfgRT != nil {
		return cfgRT.DispatchKeyFn(ctx, prefix, candidates)
	}
	return false, nil
}

// ActiveActions returns the configured Lua action specs.
func (m *ConfigManager) ActiveActions() []keymap.ActionSpec {
	m.mu.RLock()
	cfgRT := m.active
	m.mu.RUnlock()
	if cfgRT == nil {
		return nil
	}
	return cfgRT.ActionSpecs()
}

// ActivePlugins returns plugins declared in the current good config.
func (m *ConfigManager) ActivePlugins() []PluginDecl {
	m.mu.RLock()
	cfgRT := m.active
	m.mu.RUnlock()
	if cfgRT == nil {
		return nil
	}
	return append([]PluginDecl(nil), cfgRT.Plugins...)
}

// Close releases all Lua states.
func (m *ConfigManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		m.active.Close()
		m.active = nil
	}
	for id, rt := range m.clientScripts {
		rt.Close()
		delete(m.clientScripts, id)
	}
}

// Helper to suppress unused import warning if json is needed later.
var _ = json.Marshal
