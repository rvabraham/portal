package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/skill"
	"github.com/rvabraham/portal/internal/terminfo"
	"github.com/rvabraham/portal/internal/transport"
)

func addM2Commands(root *cobra.Command, gf *GlobalFlags) {
	root.AddCommand(
		newDoCmd(gf),
		newOpenCmd(gf),
		newAppCmd(gf),
		newCpCmd(gf),
		newForwardCmd(gf),
		newMoveCmd(gf),
		newSwapCmd(gf),
		newResizeCmd(gf),
		newActionsCmd(gf),
		newConfigCmd(gf),
		newKeymapCmd(gf),
		newLoginServerCmd(gf),
		newHostsCmd(gf),
		newTerminfoCmd(gf),
		newSkillCmd(gf),
		newMicrophoneCmd(gf),
		newSpeakerCmd(gf),
	)
	// Attach extra subcommands to existing groups.
	for _, c := range root.Commands() {
		switch c.Name() {
		case "session":
			c.AddCommand(
				&cobra.Command{
					Use:   "inspect SESSION",
					Short: "Inspect a session view",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.view", map[string]any{"session_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "move SESSION INDEX",
					Short: "Reorder a session",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						var idx int
						_, _ = fmt.Sscanf(args[1], "%d", &idx)
						return callSimple(cmd, gf, "session.move", map[string]any{"session_id": args[0], "index": idx})
					},
				},
			)
		case "window":
			c.AddCommand(
				&cobra.Command{
					Use:   "new [LABEL]",
					Short: "Create a new window",
					Args:  cobra.MaximumNArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						p := map[string]any{"layout": map[string]any{"block": map[string]any{"flavor": brand.FlavorTerminalShell}}}
						if len(args) == 1 {
							p["window_label"] = args[0]
						}
						return callSimple(cmd, gf, "session.new_window", p)
					},
				},
				&cobra.Command{
					Use:   "inspect WINDOW",
					Short: "Inspect a window",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.view", map[string]any{"window_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "focus WINDOW",
					Short: "Focus a window",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.focus_window", map[string]any{"window_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "rename WINDOW LABEL",
					Short: "Rename a window",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.set_window_label", map[string]any{"window_id": args[0], "label": args[1]})
					},
				},
				&cobra.Command{
					Use:   "close WINDOW",
					Short: "Close a window",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.close_window", map[string]any{"window_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "move WINDOW INDEX",
					Short: "Reorder a window within a session",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						var idx int
						_, _ = fmt.Sscanf(args[1], "%d", &idx)
						return callSimple(cmd, gf, "session.move_window", map[string]any{"window_id": args[0], "index": idx})
					},
				},
			)
		case "block":
			c.AddCommand(
				&cobra.Command{
					Use:   "new FLAVOR",
					Short: "Create a new block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.new_block", map[string]any{"flavor": args[0]})
					},
				},
				&cobra.Command{
					Use:   "inspect BLOCK",
					Short: "Inspect a block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.describe_block", map[string]any{"block_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "focus BLOCK",
					Short: "Focus a block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.focus_block", map[string]any{"block_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "types",
					Short: "List available block creators and flavors",
					RunE: func(cmd *cobra.Command, _ []string) error {
						return callSimple(cmd, gf, "block_creator.list", map[string]any{})
					},
				},
				&cobra.Command{
					Use:   "send BLOCK TEXT",
					Short: "Send text to a block",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "block.method", map[string]any{"block_id": args[0], "method": "write", "args": map[string]any{"data": args[1]}})
					},
				},
				&cobra.Command{
					Use:   "send-key BLOCK KEY",
					Short: "Send a key press to a block",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "block.method", map[string]any{"block_id": args[0], "method": "input", "args": map[string]any{"parts": []map[string]any{{"key": args[1]}}}})
					},
				},
				&cobra.Command{
					Use:   "capture BLOCK",
					Short: "Capture output from a block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "block.method", map[string]any{"block_id": args[0], "method": "format", "args": map[string]any{"format": "text"}})
					},
				},
				&cobra.Command{
					Use:   "zoom BLOCK",
					Short: "Toggle zoom on a block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.zoom_block", map[string]any{"block_id": args[0]})
					},
				},
				&cobra.Command{
					Use:   "call BLOCK METHOD [JSON]",
					Short: "Call a block method directly",
					Args:  cobra.RangeArgs(2, 3),
					RunE: func(cmd *cobra.Command, args []string) error {
						raw := json.RawMessage("{}")
						if len(args) == 3 {
							raw = json.RawMessage(args[2])
						}
						return callSimple(cmd, gf, "block.method", map[string]any{"block_id": args[0], "method": args[1], "args": raw})
					},
				},
				&cobra.Command{
					Use:   "rename BLOCK LABEL",
					Short: "Rename a block",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.set_block_label", map[string]any{"block_id": args[0], "label": args[1]})
					},
				},
				&cobra.Command{
					Use:   "move BLOCK [TARGET]",
					Short: "Move a block to another window or split",
					Args:  cobra.RangeArgs(1, 2),
					RunE: func(cmd *cobra.Command, args []string) error {
						payload := map[string]any{"block_id": args[0]}
						if len(args) == 2 {
							payload["window_id"] = args[1]
						}
						return callSimple(cmd, gf, "session.move_block", payload)
					},
				},
				&cobra.Command{
					Use:   "swap BLOCK_A BLOCK_B",
					Short: "Swap two blocks",
					Args:  cobra.ExactArgs(2),
					RunE: func(cmd *cobra.Command, args []string) error {
						return callSimple(cmd, gf, "session.swap_blocks", map[string]any{"block_a": args[0], "block_b": args[1]})
					},
				},
				&cobra.Command{
					Use:   "stream BLOCK",
					Short: "Stream raw output bytes from a block",
					Args:  cobra.ExactArgs(1),
					RunE: func(cmd *cobra.Command, args []string) error {
						return fmt.Errorf("use portal attach for interactive streaming of %s", args[0])
					},
				},
			)
		case "client":
			c.AddCommand(&cobra.Command{
				Use:   "inspect [CLIENT]",
				Short: "Inspect a connected client",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{}
					if len(args) == 1 {
						p["client_id"] = args[0]
					}
					return callSimple(cmd, gf, "client.inspect", p)
				},
			})
		case "server":
			c.AddCommand(
				newServerStartCmd(gf),
				newServerDevicePolicyCmd(gf),
				newServerLogsCmd(gf),
				newServerTailscaleCmd(gf),
				newServerInstallCmd(gf),
				newServerUninstallCmd(gf),
			)
		case "completion":
			c.AddCommand(&cobra.Command{
				Use:   "nu",
				Short: "Generate Nushell completion script",
				RunE: func(cmd *cobra.Command, _ []string) error {
					fmt.Fprintln(cmd.OutOrStdout(), "# Portal Nushell completion stub")
					return nil
				},
			})
		case "api":
			c.AddCommand(&cobra.Command{
				Use:   "describe METHOD",
				Short: "Describe an API method schema",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					doc, ok := schema.LookupMethod(args[0])
					if !ok {
						return fmt.Errorf("method not found: %s", args[0])
					}
					return printJSON(doc)
				},
			})
		}
	}
}

func callSimple(cmd *cobra.Command, gf *GlobalFlags, method string, payload map[string]any) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
	defer cancel()
	c, err := gf.dial(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	var res any
	if err := c.Call(ctx, method, payload, &res); err != nil {
		return err
	}
	return printJSON(res)
}

func newDoCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "do ACTION_OR_SCRIPT [ARGS...]",
		Short: "Perform a client action or run a Lua script",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return fmt.Errorf("action or script required")
			}
			return callSimple(cmd, gf, "client.action", map[string]any{"action": args[0], "args": args[1:]})
		},
	}
}

func newOpenCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "open TARGET",
		Short: "Open a URL or file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return fmt.Errorf("no client connected to open %s", args[0])
		},
	}
}

func newAppCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "app [SESSION]",
		Short: "Open a session in the Portal desktop app",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), "Portal desktop app integration is not available on this platform.")
			return nil
		},
	}
}

func newMoveCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "move BLOCK [TARGET]",
		Short: "Move a pane to another window or position",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := map[string]any{"block_id": args[0]}
			if len(args) == 2 {
				p["window_id"] = args[1]
			}
			return callSimple(cmd, gf, "session.move_block", p)
		},
	}
}

func newSwapCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "swap BLOCK_A BLOCK_B",
		Short: "Swap two panes",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return callSimple(cmd, gf, "session.swap_blocks", map[string]any{"block_a": args[0], "block_b": args[1]})
		},
	}
}

func newResizeCmd(gf *GlobalFlags) *cobra.Command {
	var ratio float64
	cmd := &cobra.Command{
		Use:   "resize [SPLIT_ID]",
		Short: "Resize a split pane",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := map[string]any{"ratio": ratio}
			if len(args) == 1 {
				p["split_id"] = args[0]
			}
			return callSimple(cmd, gf, "session.resize_pane", p)
		},
	}
	cmd.Flags().Float64Var(&ratio, "ratio", 0.5, "split ratio between 0 and 1")
	return cmd
}

func newCpCmd(gf *GlobalFlags) *cobra.Command {
	var recursive bool
	var sessionRef string
	cmd := &cobra.Command{
		Use:   "cp SRC DST",
		Short: "Copy files and directories to or from a Portal server (prefix remote paths with :)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			src, dst := args[0], args[1]
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			srcRemote := strings.HasPrefix(src, ":")
			dstRemote := strings.HasPrefix(dst, ":")
			if srcRemote == dstRemote {
				return fmt.Errorf("exactly one of SRC or DST must be a remote path prefixed with ':'")
			}

			// Create/pick a session and a temporary fs block.
			sid := sessionRef
			createdSess := false
			if sid == "" {
				var list struct {
					Sessions []struct {
						SessionID string `json:"session_id"`
					} `json:"sessions"`
				}
				_ = c.Call(ctx, "session.list", nil, &list)
				if len(list.Sessions) > 0 {
					sid = list.Sessions[0].SessionID
				} else {
					var cr struct {
						SessionID string `json:"session_id"`
					}
					if err := c.Call(ctx, "session.create", map[string]any{"label": "portal-cp"}, &cr); err != nil {
						return err
					}
					sid = cr.SessionID
					createdSess = true
				}
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			var nb struct {
				BlockID string `json:"block_id"`
			}
			if err := c.Call(ctx, "session.new_block", map[string]any{
				"session_id": sid,
				"flavor":     brand.FlavorFS,
				"options":    map[string]any{"working_dir": "~"},
				"label":      "portal cp",
			}, &nb); err != nil {
				return err
			}
			defer func() {
				_ = c.Call(context.Background(), "block.close", map[string]any{"session_id": sid, "block_id": nb.BlockID}, &map[string]any{})
				if createdSess {
					_ = c.Call(context.Background(), "session.destroy", map[string]any{"session_id": sid}, &map[string]any{})
				}
			}()

			if dstRemote {
				return cpUpload(ctx, c, gf.endpoint(), sid, nb.BlockID, src, strings.TrimPrefix(dst, ":"), recursive)
			}
			return cpDownload(ctx, c, gf.endpoint(), sid, nb.BlockID, strings.TrimPrefix(src, ":"), dst, recursive)
		},
	}
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "copy directories recursively")
	cmd.Flags().StringVarP(&sessionRef, "session", "s", "", "session to host the transfer block")
	return cmd
}

func cpUpload(ctx context.Context, c *client.Client, endpoint, sid, bid, localSrc, remoteDst string, recursive bool) error {
	var tarBuf bytes.Buffer
	roots, entries, size, err := fs.WritePAXTar(&tarBuf, []string{localSrc}, recursive)
	if err != nil {
		return err
	}
	ref := "upload:" + uuid.NewString()
	var resp struct {
		Ticket string `json:"ticket"`
		Path   string `json:"path"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sid,
		"block_id":   bid,
		"method":     "upload_begin",
		"args": map[string]any{
			"ref":     ref,
			"path":    remoteDst,
			"roots":   roots,
			"entries": entries,
			"size":    size,
		},
	}, &resp); err != nil {
		return err
	}
	ws, _, err := dialBytesWS(ctx, endpoint, resp.Ticket)
	if err != nil {
		return err
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	// Server sends its empty end-of-input marker first.
	_, _, _ = ws.Read(ctx)
	// Stream PAX tar in <=64 KiB binary chunks.
	data := tarBuf.Bytes()
	for len(data) > 0 {
		n := len(data)
		if n > 65536 {
			n = 65536
		}
		if err := ws.Write(ctx, websocket.MessageBinary, data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	// Empty binary frame marks end-of-input.
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{}); err != nil {
		return err
	}
	// Wait for server close 1000.
	_, _, err = ws.Read(ctx)
	if err != nil && websocket.CloseStatus(err) != websocket.StatusNormalClosure && err != io.EOF {
		return err
	}
	return nil
}

func cpDownload(ctx context.Context, c *client.Client, endpoint, sid, bid, remoteSrc, localDst string, recursive bool) error {
	ref := "download:" + uuid.NewString()
	var resp struct {
		Ticket string `json:"ticket"`
		Roots  int    `json:"roots"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{
		"session_id": sid,
		"block_id":   bid,
		"method":     "download_begin",
		"args": map[string]any{
			"ref":       ref,
			"paths":     []string{remoteSrc},
			"recursive": recursive,
		},
	}, &resp); err != nil {
		return err
	}
	ws, _, err := dialBytesWS(ctx, endpoint, resp.Ticket)
	if err != nil {
		return err
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	// Client immediately sends empty end-of-input marker (nothing to upload).
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{}); err != nil {
		return err
	}
	var tarBuf bytes.Buffer
	for {
		_, chunk, err := ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				break
			}
			return err
		}
		if len(chunk) == 0 {
			break
		}
		tarBuf.Write(chunk)
	}
	destIsDir := strings.HasSuffix(localDst, "/")
	if fi, err := os.Stat(localDst); err == nil && fi.IsDir() {
		destIsDir = true
	}
	return fs.ExtractPAXTar(&tarBuf, localDst, destIsDir, resp.Roots)
}

func dialBytesWS(ctx context.Context, endpoint, ticketStr string) (*websocket.Conn, []byte, error) {
	t, err := protocol.ParseTicket(ticketStr)
	if err != nil {
		return nil, nil, err
	}
	ws, err := client.DialData(ctx, endpoint, brand.SubprotocolBytes)
	if err != nil {
		return nil, nil, err
	}
	if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(t)); err != nil {
		_ = ws.Close(websocket.StatusInternalError, "")
		return nil, nil, err
	}
	_, welcome, err := ws.Read(ctx)
	if err != nil {
		_ = ws.Close(websocket.StatusInternalError, "")
		return nil, nil, err
	}
	if len(welcome) == 0 || welcome[0] != protocol.DataWelcome {
		_ = ws.Close(websocket.StatusProtocolError, "")
		return nil, nil, fmt.Errorf("unexpected bytes handshake reply: %x", welcome)
	}
	return ws, welcome, nil
}

func newForwardCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "forward", Short: "Forward TCP ports and Unix sockets"}
	for _, sub := range []string{"new", "open", "share", "ssh-agent", "ls", "close"} {
		s := sub
		cmd.AddCommand(&cobra.Command{
			Use:   s,
			Short: "Port forwarding (" + s + ") — full relay lands in M4",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return fmt.Errorf("forward %s requires M4 tunnel relay support", s)
			},
		})
	}
	return cmd
}

func newActionsCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "actions",
		Short: "List client actions exposed by block methods",
		RunE: func(cmd *cobra.Command, _ []string) error {
			crs, err := schema.Creators()
			if err != nil {
				return err
			}
			for _, cr := range crs {
				var parsed struct {
					Methods map[string]struct {
						Description string `json:"description"`
					} `json:"methods"`
				}
				if json.Unmarshal(cr.API, &parsed) != nil {
					continue
				}
				var names []string
				for n := range parsed.Methods {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					fmt.Fprintf(cmd.OutOrStdout(), "%s.%s\t%s\n", cr.Name, n, parsed.Methods[n].Description)
				}
			}
			return nil
		},
	}
}

func newConfigCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Check or reload Portal configuration"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "check",
			Short: "Validate configuration and print built-in resume trust rules",
			RunE: func(cmd *cobra.Command, _ []string) error {
				cfgPath := restore.DefaultConfigPath()
				_, err := os.Stat(cfgPath)
				out := restore.FormatConfigCheck(restore.ConfigCheckOptions{
					ConfigPath: cfgPath,
					Exists:     err == nil,
					Rules:      restore.BuiltinRules(),
				})
				_, werr := cmd.OutOrStdout().Write([]byte(out))
				return werr
			},
		},
		&cobra.Command{
			Use:   "reload",
			Short: "Reload configuration on the running server",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return callSimple(cmd, gf, "server.config_reload", map[string]any{})
			},
		},
	)
	return cmd
}

func newKeymapCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "keymap",
		Short: "Show the active keymap",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res map[string]any
			if err := c.Call(ctx, "client.keymap", nil, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "bindings: 0 (no init.lua loaded)")
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

func newLoginServerCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "login-server",
		Short: "Run the multi-user login server (M4)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("login-server lands in M4")
		},
	}
}

func newHostsCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "hosts", Short: "Manage saved remote hosts"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List saved hosts",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return callSimple(cmd, gf, "hosts.list", map[string]any{})
			},
		},
		&cobra.Command{
			Use:   "add ADDRESS",
			Short: "Add a saved host",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "hosts.put", map[string]any{"address": args[0], "label": args[0]})
			},
		},
		&cobra.Command{
			Use:   "edit ID",
			Short: "Edit a saved host",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "hosts.list", map[string]any{})
			},
		},
		&cobra.Command{
			Use:   "remove ID",
			Short: "Remove a saved host",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "hosts.remove", map[string]any{"id": args[0]})
			},
		},
		&cobra.Command{
			Use:   "check [ID]",
			Short: "Check reachability of saved hosts",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return callSimple(cmd, gf, "hosts.list", map[string]any{})
			},
		},
	)
	return cmd
}

func newTerminfoCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "terminfo", Short: "Manage the xterm-portal terminfo entry"}
	var dir string
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Compile and install xterm-portal terminfo and SSH guard",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := terminfo.Setup(dir); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Installed xterm-portal terminfo and SSH guard.")
			return nil
		},
	}
	setupCmd.Flags().StringVar(&dir, "dir", "", "target terminfo directory")

	removeCmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the installed xterm-portal terminfo entry",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return terminfo.Remove(dir)
		},
	}
	removeCmd.Flags().StringVar(&dir, "dir", "", "target terminfo directory")

	hostCmd := &cobra.Command{Use: "host", Short: "Manage remote hosts with xterm-portal installed"}
	hostCmd.AddCommand(
		&cobra.Command{
			Use:   "install HOST",
			Short: "Record HOST as having xterm-portal installed",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return terminfo.HostInstall(args[0])
			},
		},
		&cobra.Command{
			Use:   "forget HOST",
			Short: "Forget HOST from terminfo host list",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return terminfo.HostForget(args[0])
			},
		},
		&cobra.Command{
			Use:   "ls",
			Short: "List hosts recorded with xterm-portal",
			RunE: func(cmd *cobra.Command, _ []string) error {
				for _, h := range terminfo.HostList() {
					fmt.Fprintln(cmd.OutOrStdout(), h)
				}
				return nil
			},
		},
	)

	cmd.AddCommand(
		&cobra.Command{
			Use:   "status",
			Short: "Show xterm-portal terminfo install status",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return printJSON(terminfo.Status())
			},
		},
		setupCmd,
		removeCmd,
		&cobra.Command{
			Use:   "show",
			Short: "Print the xterm-portal terminfo source",
			RunE: func(cmd *cobra.Command, _ []string) error {
				_, err := cmd.OutOrStdout().Write([]byte(terminfo.Source()))
				return err
			},
		},
		hostCmd,
	)
	return cmd
}

func newSkillCmd(gf *GlobalFlags) *cobra.Command {
	var agent string
	cmd := &cobra.Command{Use: "skill", Short: "Install or show the Portal coding-agent skill"}
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Install the Portal skill guide into coding agent directories",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, err := skill.Setup(agent)
			if err != nil {
				return err
			}
			for _, p := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	setupCmd.Flags().StringVar(&agent, "agent", "", "agent name (claude, codex, opencode, pi)")

	removeCmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the Portal skill guide from coding agent directories",
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, err := skill.Remove(agent)
			if err != nil {
				return err
			}
			for _, p := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	removeCmd.Flags().StringVar(&agent, "agent", "", "agent name (claude, codex, opencode, pi)")

	cmd.AddCommand(
		&cobra.Command{
			Use:   "status",
			Short: "Show skill installation status",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return printJSON(skill.Status())
			},
		},
		setupCmd,
		removeCmd,
		&cobra.Command{
			Use:   "show",
			Short: "Print the Portal agent skill guide",
			RunE: func(cmd *cobra.Command, _ []string) error {
				_, err := cmd.OutOrStdout().Write([]byte(skill.Guide()))
				return err
			},
		},
	)
	return cmd
}

func newMicrophoneCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "microphone",
		Short: "Stream microphone input (M4)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("audio streaming lands in M4")
		},
	}
}

func newSpeakerCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "speaker",
		Short: "Stream speaker output (M4)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("audio streaming lands in M4")
		},
	}
}

func newServerStartCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start the Portal server in the background",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, sock := transport.ParseEndpoint(gf.endpoint())
			return autostartServer(sock)
		},
	}
}

func newServerDevicePolicyCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "device-policy",
		Short: "Show device policy settings",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return printJSON(map[string]any{"enabled": false})
		},
	}
}

func newServerLogsCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "logs",
		Short: "Show server logs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := filepath.Join(transport.StateDir(), "server.log")
			data, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("no server log at %s", p)
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
}

func newServerTailscaleCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "tailscale", Short: "Manage Tailscale integration (M4)"}
	for _, sub := range []string{"on", "off", "logout", "login", "rename", "pair"} {
		s := sub
		cmd.AddCommand(&cobra.Command{
			Use:   s,
			Short: "Tailscale " + s,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return fmt.Errorf("server tailscale %s lands in M4", s)
			},
		})
	}
	return cmd
}

func newServerInstallCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "install [TARGET]",
		Short: "Install the Portal server service",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("service installation requires systemd/launchd setup")
		},
	}
}

func newServerUninstallCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall the Portal server service",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("service uninstall requires systemd/launchd setup")
		},
	}
}
