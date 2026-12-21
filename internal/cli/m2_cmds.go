package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/protocol/schema"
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
		newSSHBridgeCmd(),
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
			var blockNewSess string
			var blockNewLabel string
			var blockNewJSON bool
			blockNewCmd := &cobra.Command{
				Use:   "new FLAVOR [OPTIONS_JSON]",
				Short: "Create a new block",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
					defer cancel()
					c, err := gf.dial(ctx)
					if err != nil {
						return err
					}
					defer c.Close()
					sid, err := resolveSessionID(ctx, c, blockNewSess)
					if err != nil {
						return err
					}
					if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
						return err
					}
					payload := map[string]any{
						"session_id": sid,
						"flavor":     args[0],
					}
					if blockNewLabel != "" {
						payload["label"] = blockNewLabel
					}
					if len(args) == 2 {
						payload["options"] = json.RawMessage(args[1])
					}
					var out map[string]any
					if err := c.Call(ctx, "session.new_block", payload, &out); err != nil {
						return err
					}
					if blockNewJSON {
						return printJSON(out)
					}
					fmt.Fprintln(cmd.OutOrStdout(), out["block_id"])
					return nil
				},
			}
			blockNewCmd.Flags().StringVarP(&blockNewSess, "session", "s", "", "session ID or label")
			blockNewCmd.Flags().StringVar(&blockNewLabel, "label", "", "block label")
			blockNewCmd.Flags().BoolVar(&blockNewJSON, "json", false, "output JSON")
			c.AddCommand(
				blockNewCmd,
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
				newBlockCallCmd(gf),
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
					Use:   "stream BLOCK [DATA_REF]",
					Short: "Stream raw output bytes from a block",
					Args:  cobra.RangeArgs(1, 2),
					RunE: func(cmd *cobra.Command, args []string) error {
						dataRef := "terminal"
						if len(args) == 2 && args[1] != "" {
							dataRef = args[1]
						}
						ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
						defer stop()
						c, err := gf.dial(ctx)
						if err != nil {
							return err
						}
						defer c.Close()
						sid, bid, err := resolveBlock(ctx, c, "", args[0])
						if err != nil {
							return err
						}
						if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
							return err
						}
						subproto := brand.SubprotocolTerminal
						if dataRef != "terminal" {
							subproto = brand.SubprotocolBytes
						}
						var dc struct {
							Ticket string `json:"ticket"`
						}
						if err := c.Call(ctx, "data.connect", map[string]any{
							"session_id":  sid,
							"block_id":    bid,
							"data_ref_id": dataRef,
							"subprotocol": subproto,
						}, &dc); err != nil {
							return err
						}
						tok, err := protocol.ParseTicket(dc.Ticket)
						if err != nil {
							return err
						}
						ws, err := client.DialData(ctx, gf.endpoint(), subproto)
						if err != nil {
							return err
						}
						defer ws.Close(websocket.StatusNormalClosure, "")
						if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok)); err != nil {
							return err
						}
						_, welcome, err := ws.Read(ctx)
						if err != nil {
							return err
						}
						if len(welcome) == 0 || welcome[0] != protocol.DataWelcome {
							return fmt.Errorf("unexpected stream handshake reply: %x", welcome)
						}
						if subproto == brand.SubprotocolBytes {
							_ = ws.Write(ctx, websocket.MessageBinary, []byte{})
						}
						for {
							_, msg, err := ws.Read(ctx)
							if err != nil {
								if ctx.Err() != nil || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
									return nil
								}
								return err
							}
							if len(msg) == 0 {
								return nil
							}
							if subproto == brand.SubprotocolTerminal {
								if rmsg, rest, ok := protocol.DecodeRex1(msg); ok {
									if len(rest) > 0 {
										_, _ = cmd.OutOrStdout().Write(rest)
									}
									if rmsg.Type == "child_exited" {
										return nil
									}
									continue
								}
								_, _ = cmd.OutOrStdout().Write(msg)
							} else {
								_, _ = cmd.OutOrStdout().Write(msg)
							}
						}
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
					return writeNushellCompletion(cmd.Root(), cmd.OutOrStdout())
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
	return newM3DoCmd(gf)
}

func newOpenCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "open TARGET",
		Short: "Open a URL or file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			if c, err := gf.dial(ctx); err == nil {
				defer c.Close()
				var cl struct {
					Clients []struct {
						ClientID string `json:"client_id"`
					} `json:"clients"`
				}
				if err := c.Call(ctx, "client.list", map[string]any{}, &cl); err == nil {
					for _, rec := range cl.Clients {
						var out any
						if err := c.Call(ctx, "client.perform", map[string]any{
							"client_id": rec.ClientID,
							"action":    "client.open",
							"args":      map[string]any{"target": target},
							"origin":    "cli",
						}, &out); err == nil {
							return nil
						}
					}
				}
			}
			// Fallback to OS opener when no interactive client handled it.
			opener := "xdg-open"
			if runtime.GOOS == "darwin" {
				opener = "open"
			}
			bin, err := exec.LookPath(opener)
			if err != nil {
				return fmt.Errorf("no client connected to open %s (and %s not found)", target, opener)
			}
			return exec.CommandContext(ctx, bin, target).Start()
		},
	}
}

func newAppCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "app [SESSION]",
		Short: "Open a session in the Portal desktop app",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if runtime.GOOS == "darwin" {
				u := "portal://"
				if len(args) == 1 && args[0] != "" {
					u = "portal://session/" + args[0]
				}
				if err := exec.CommandContext(cmd.Context(), "open", "-a", "Portal", u).Run(); err == nil {
					return nil
				}
			}
			return fmt.Errorf("Portal desktop app is not available on this platform")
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
	return newM4ForwardCmd(gf)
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
	return newM3ConfigCmd(gf)
}

func newKeymapCmd(gf *GlobalFlags) *cobra.Command {
	return newM3KeymapCmd(gf)
}

func newLoginServerCmd(gf *GlobalFlags) *cobra.Command {
	return newM4LoginServerCmd(gf)
}

func newHostsCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "hosts", Short: "Manage saved remote hosts"}
	var editLabel string
	var editAddr string
	var editUser string
	editCmd := &cobra.Command{
		Use:   "edit ID",
		Short: "Edit a saved host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if editLabel == "" && editAddr == "" && editUser == "" {
				return fmt.Errorf("specify at least one of --label, --address, or --user")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var list struct {
				Hosts []struct {
					ID      string            `json:"id"`
					Label   string            `json:"label"`
					Address string            `json:"address"`
					User    string            `json:"user"`
					Options map[string]string `json:"options"`
				} `json:"hosts"`
			}
			if err := c.Call(ctx, "hosts.list", map[string]any{}, &list); err != nil {
				return err
			}
			target := args[0]
			for _, h := range list.Hosts {
				if h.ID == target || strings.EqualFold(h.Label, target) {
					if editLabel != "" {
						h.Label = editLabel
					}
					if editAddr != "" {
						h.Address = editAddr
					}
					if editUser != "" {
						h.User = editUser
					}
					var out any
					if err := c.Call(ctx, "hosts.put", map[string]any{"host": h}, &out); err != nil {
						return err
					}
					return printJSON(out)
				}
			}
			return fmt.Errorf("host %q not found", target)
		},
	}
	editCmd.Flags().StringVar(&editLabel, "label", "", "new label for the host")
	editCmd.Flags().StringVar(&editAddr, "address", "", "new endpoint address for the host")
	editCmd.Flags().StringVar(&editUser, "user", "", "new SSH username for the host")

	var checkJSON bool
	checkCmd := &cobra.Command{
		Use:   "check [ID...]",
		Short: "Check reachability of saved hosts",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var list struct {
				Hosts []struct {
					ID      string `json:"id"`
					Label   string `json:"label"`
					Address string `json:"address"`
				} `json:"hosts"`
			}
			if err := c.Call(ctx, "hosts.list", map[string]any{}, &list); err != nil {
				return err
			}
			filter := map[string]bool{}
			for _, a := range args {
				filter[strings.ToLower(a)] = true
			}
			type checkResult struct {
				ID      string `json:"id"`
				Label   string `json:"label"`
				Address string `json:"address"`
				Status  string `json:"status"`
				Detail  string `json:"detail,omitempty"`
			}
			results := make([]checkResult, 0, len(list.Hosts))
			for _, h := range list.Hosts {
				if len(filter) > 0 && !filter[strings.ToLower(h.ID)] && !filter[strings.ToLower(h.Label)] {
					continue
				}
				status, detail := probeHostEndpoint(ctx, h.Address)
				results = append(results, checkResult{ID: h.ID, Label: h.Label, Address: h.Address, Status: status, Detail: detail})
			}
			if checkJSON {
				return printJSON(map[string]any{"results": results})
			}
			for _, r := range results {
				if r.Detail != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t(%s)\n", r.Label, r.Address, r.Status, r.Detail)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", r.Label, r.Address, r.Status)
				}
			}
			return nil
		},
	}
	checkCmd.Flags().BoolVar(&checkJSON, "json", false, "output JSON")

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
		editCmd,
		&cobra.Command{
			Use:   "remove ID",
			Short: "Remove a saved host",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "hosts.remove", map[string]any{"id": args[0]})
			},
		},
		checkCmd,
	)
	return cmd
}

func probeHostEndpoint(ctx context.Context, addr string) (string, string) {
	if addr == "" {
		return "not reachable from here", "empty endpoint"
	}
	scheme, target := transport.ParseEndpoint(addr)
	var d net.Dialer
	d.Timeout = 2 * time.Second
	switch scheme {
	case "unix":
		conn, err := d.DialContext(ctx, "unix", target)
		if err != nil {
			return "not reachable from here", err.Error()
		}
		_ = conn.Close()
		return "reachable", ""
	case "ssh":
		u, err := url.Parse(addr)
		if err != nil || u.Host == "" {
			return "not reachable from here", "invalid ssh endpoint"
		}
		host, port, err := net.SplitHostPort(u.Host)
		if err != nil {
			host = u.Host
			port = "22"
		}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
		if err != nil {
			return "not reachable from here", err.Error()
		}
		_ = conn.Close()
		return "reachable", "ssh tcp port open"
	case "ws", "http":
		u, err := url.Parse(addr)
		if err != nil || u.Host == "" {
			return "not reachable from here", "invalid endpoint url"
		}
		host, port, err := net.SplitHostPort(u.Host)
		if err != nil {
			host = u.Host
			if u.Scheme == "wss" || u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
		if err != nil {
			return "not reachable from here", err.Error()
		}
		_ = conn.Close()
		return "reachable", ""
	case "tailnet":
		return "not reachable from here", "tailnet check requires active tailscale daemon"
	default:
		conn, err := d.DialContext(ctx, "tcp", target)
		if err != nil {
			return "not reachable from here", err.Error()
		}
		_ = conn.Close()
		return "reachable", ""
	}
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
	return newM4MicrophoneCmd(gf)
}

func newSpeakerCmd(gf *GlobalFlags) *cobra.Command {
	return newM4SpeakerCmd(gf)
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
	return newM4ServerDevicePolicyCmd(gf)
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
	return newM4ServerTailscaleCmd(gf)
}

func writeNushellCompletion(root *cobra.Command, w io.Writer) error {
	fmt.Fprintln(w, "# Nushell completions for portal")
	var walk func(cmd *cobra.Command, path string)
	walk = func(cmd *cobra.Command, path string) {
		if cmd.Hidden {
			return
		}
		desc := strings.ReplaceAll(cmd.Short, `"`, `'`)
		if desc != "" {
			fmt.Fprintf(w, "# %s\n", desc)
		}
		fmt.Fprintf(w, "export extern \"%s\" [\n", path)
		fmt.Fprintln(w, "    --help(-h) # Show help")
		fmt.Fprintln(w, "]")
		for _, sub := range cmd.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			walk(sub, path+" "+sub.Name())
		}
	}
	walk(root, root.Name())
	return nil
}

func defaultServiceUnitPath(dir string) string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		if dir == "" {
			dir = filepath.Join(home, "Library", "LaunchAgents")
		}
		return filepath.Join(dir, "dev.portal.server.plist")
	}
	if dir == "" {
		dir = filepath.Join(home, ".config", "systemd", "user")
	}
	return filepath.Join(dir, "portal.service")
}

func renderServiceUnit(exe string) string {
	if runtime.GOOS == "darwin" {
		return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>dev.portal.server</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>server</string>
    <string>run</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
`, exe)
	}
	return fmt.Sprintf(`[Unit]
Description=Portal Terminal Server
After=network.target

[Service]
ExecStart=%s server run
Restart=on-failure

[Install]
WantedBy=default.target
`, exe)
}

func newBlockCallCmd(gf *GlobalFlags) *cobra.Command {
	var callSession, callBlock string
	cmd := &cobra.Command{
		Use:   "call [BLOCK] METHOD [JSON]",
		Short: "Call a block method directly",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			blockRef := callBlock
			var method string
			raw := json.RawMessage("{}")
			if blockRef != "" {
				method = args[0]
				if len(args) >= 2 {
					raw = json.RawMessage(args[1])
				}
			} else {
				if len(args) < 2 {
					return fmt.Errorf("specify BLOCK and METHOD, or pass --block BLOCK METHOD")
				}
				blockRef = args[0]
				method = args[1]
				if len(args) >= 3 {
					raw = json.RawMessage(args[2])
				}
			}
			sid, bid, err := resolveBlock(ctx, c, callSession, blockRef)
			if err != nil {
				return err
			}
			var out any
			if err := c.Call(ctx, "block.method", map[string]any{
				"session_id": sid,
				"block_id":   bid,
				"method":     method,
				"args":       raw,
			}, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	cmd.Flags().StringVarP(&callSession, "session", "s", "", "session containing the block")
	cmd.Flags().StringVarP(&callBlock, "block", "b", "", "block ID or label")
	return cmd
}

func newServerInstallCmd(gf *GlobalFlags) *cobra.Command {
	var dir string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "install [TARGET]",
		Short: "Install the Portal server service unit",
		RunE: func(cmd *cobra.Command, _ []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			unitPath := defaultServiceUnitPath(dir)
			content := renderServiceUnit(exe)
			if dryRun {
				_, err := io.WriteString(cmd.OutOrStdout(), content)
				return err
			}
			if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
				return err
			}
			return printJSON(map[string]any{"installed": true, "path": unitPath})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "override target unit directory")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the unit file without writing it")
	return cmd
}

func newServerUninstallCmd(gf *GlobalFlags) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall the Portal server service unit",
		RunE: func(cmd *cobra.Command, _ []string) error {
			unitPath := defaultServiceUnitPath(dir)
			if err := os.Remove(unitPath); err != nil {
				if os.IsNotExist(err) {
					return printJSON(map[string]any{"removed": false, "path": unitPath})
				}
				return err
			}
			return printJSON(map[string]any{"removed": true, "path": unitPath})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "override target unit directory")
	return cmd
}
