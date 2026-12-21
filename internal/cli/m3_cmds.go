package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/keymap"
	"github.com/rvabraham/portal/internal/lua"
)

func newM3ConfigCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and reload Portal Lua configuration",
	}
	cmd.AddCommand(
		newM3ConfigCheckCmd(),
		newM3ConfigReloadCmd(gf),
	)
	return cmd
}

func newM3ConfigCheckCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check [PATH]",
		Short: "Validate init.lua without changing the running server",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) > 0 {
				path = args[0]
			}
			mgr := lua.NewConfigManager(path, "", nil)
			res := mgr.Check(path)
			if asJSON {
				return printJSON(res)
			}
			if res.Formatted != "" {
				fmt.Fprint(cmd.OutOrStdout(), res.Formatted)
			}
			for _, d := range res.Diagnostics {
				src := d.Source
				if src == "" {
					src = filepath.Base(res.Path)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %s: %s\n", d.Severity, src, d.Message)
			}
			if res.HasErrors {
				return fmt.Errorf("config check failed")
			}
			if len(res.Diagnostics) == 0 && res.Formatted == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: ok (%d bindings, %d actions, %d plugins)\n", res.Path, res.Bindings, res.Actions, res.Plugins)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newM3ConfigReloadCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "reload",
		Short: "Reload init.lua on the server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var out map[string]any
			if err := c.Call(ctx, "server.config_reload", nil, &out); err != nil {
				return err
			}
			if asJSON {
				return printJSON(out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "reloaded generation=%v hash=%v\n", out["generation"], out["hash"])
			if errMsg, ok := out["error"].(string); ok && errMsg != "" {
				return errors.New(errMsg)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newM3KeymapCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "keymap",
		Short: "Show resolved keybindings and diagnostics",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res keymap.Result
			if err := c.Call(ctx, "client.keymap", map[string]any{}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			fmt.Fprint(cmd.OutOrStdout(), keymap.FormatTable(&res))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newM3DoCmd(gf *GlobalFlags) *cobra.Command {
	var inlineCode string
	var argsJSON string
	var allEvents bool
	var asJSON bool
	var asAction bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "do (ACTION | SCRIPT | -e CODE) [k=v...]",
		Short: "Run a Lua script or invoke a configured action",
		RunE: func(cmd *cobra.Command, pos []string) error {
			if timeout <= 0 {
				timeout = gf.Timeout
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			parsedArgs := map[string]any{}
			if argsJSON != "" {
				if err := json.Unmarshal([]byte(argsJSON), &parsedArgs); err != nil {
					return fmt.Errorf("invalid --args JSON: %w", err)
				}
			}
			kvStart := 0
			if inlineCode == "" && len(pos) > 0 {
				kvStart = 1
			}
			for _, kv := range pos[kvStart:] {
				if idx := strings.IndexByte(kv, '='); idx > 0 {
					parsedArgs[kv[:idx]] = kv[idx+1:]
				}
			}

			// Inline Lua code (-e) or script file.
			isScript := inlineCode != "" || (!asAction && len(pos) > 0 && (strings.HasSuffix(pos[0], ".lua") || fileExists(pos[0])))
			if isScript {
				host := &rpcLuaHost{c: c, out: cmd.ErrOrStderr()}
				opts := lua.RuntimeOptions{
					Mode: lua.ModeScript,
					Host: host,
					Args: parsedArgs,
					Output: func(s string) {
						fmt.Fprintln(cmd.OutOrStdout(), s)
					},
				}
				var src string
				var name string
				if inlineCode != "" {
					src = inlineCode
					name = "-e"
				} else {
					b, err := os.ReadFile(pos[0])
					if err != nil {
						return err
					}
					src = string(b)
					name = pos[0]
					opts.EntryPath = pos[0]
					opts.BaseDir = filepath.Dir(pos[0])
				}
				_ = allEvents
				rt := lua.NewRuntime(opts)
				defer rt.Close()
				res, err := rt.LoadString(src, name)
				var stopped lua.ErrStopped
				if err != nil && !errors.As(err, &stopped) {
					return err
				}
				if rt.HasEventLoop() && err == nil {
					if lerr := rt.RunLoop(ctx); lerr != nil && !errors.As(lerr, &stopped) {
						return lerr
					}
				}
				if asJSON {
					val, _ := lua.ToJSONValue(res)
					return printJSON(map[string]any{"result": val})
				}
				if res != nil && res.String() != "nil" {
					fmt.Fprintln(cmd.OutOrStdout(), res.String())
				}
				return nil
			}

			if len(pos) == 0 {
				return fmt.Errorf("expected ACTION, SCRIPT, or -e CODE")
			}
			var out map[string]any
			if err := c.Call(ctx, "client.action", map[string]any{
				"action": pos[0],
				"args":   parsedArgs,
			}, &out); err != nil {
				return err
			}
			if asJSON {
				return printJSON(out)
			}
			if r, ok := out["result"]; ok && r != nil {
				fmt.Fprintln(cmd.OutOrStdout(), r)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&inlineCode, "eval", "e", "", "inline Lua code to execute")
	cmd.Flags().StringVar(&argsJSON, "args", "", "JSON object of action/script arguments")
	cmd.Flags().BoolVar(&allEvents, "all", false, "include server-wide events")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().BoolVar(&asAction, "action", false, "treat target as an action name")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "execution timeout")
	return cmd
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

type rpcLuaHost struct {
	c   *client.Client
	out interface{ Write([]byte) (int, error) }
}

func (h *rpcLuaHost) Call(ctx context.Context, method string, args map[string]any) (any, error) {
	var out any
	err := h.c.Call(ctx, method, args, &out)
	return out, err
}

func (h *rpcLuaHost) QueueClientAction(clientID, action string, args map[string]any) error {
	var out any
	return h.c.Call(context.Background(), "client.action", map[string]any{
		"client_id": clientID,
		"action":    action,
		"args":      args,
	}, &out)
}

func (h *rpcLuaHost) Prompt(ctx context.Context, kind string, opts map[string]any) (any, string, string) {
	return nil, "unsupported", "prompts are not supported in portal do scripts"
}

func (h *rpcLuaHost) ExecSession(ctx context.Context, sessionID string, argv []string, opts map[string]any) (any, error) {
	return nil, errors.New("rex.exec.session requires server-side session host")
}

func (h *rpcLuaHost) Log(level, source, msg string) {
	fmt.Fprintf(h.out, "[%s] %s: %s\n", level, source, msg)
}

func (h *rpcLuaHost) Servers() []string { return []string{"local"} }

func (h *rpcLuaHost) CallServer(ctx context.Context, label, method string, args map[string]any) (any, error) {
	return h.Call(ctx, method, args)
}

func (h *rpcLuaHost) ResolveBlock(ctx context.Context, sessionID, target string) (string, string, string, error) {
	var out struct {
		Results []struct {
			Status string `json:"status"`
			Target *struct {
				SessionID string `json:"session_id"`
				BlockID   string `json:"block_id"`
			} `json:"target"`
		} `json:"results"`
	}
	req := map[string]any{"kinds": []string{"block"}, "queries": []string{target}}
	if sessionID != "" {
		req["scope"] = map[string]any{"session": sessionID}
	}
	if err := h.c.Call(ctx, "target.resolve", req, &out); err != nil {
		return "", "", "", err
	}
	if len(out.Results) > 0 && out.Results[0].Target != nil {
		t := out.Results[0].Target
		return t.BlockID, t.SessionID, "", nil
	}
	return "", "", "", fmt.Errorf("block %q not found", target)
}
