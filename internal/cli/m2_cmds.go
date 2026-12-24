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
			var sessInspectJSON bool
			sessInspectCmd := &cobra.Command{
				Use:   "inspect SESSION",
				Short: "Inspect a session view",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = sessInspectJSON
					return callSimple(cmd, gf, "session.view", map[string]any{"session_id": args[0]})
				},
			}
			sessInspectCmd.Flags().BoolVar(&sessInspectJSON, "json", false, "output session information as JSON")

			var sessMoveBefore, sessMoveAfter string
			var sessMoveIndex int
			sessMoveCmd := &cobra.Command{
				Use:   "move SESSION [INDEX]",
				Short: "Reorder a session",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{"session_id": args[0]}
					if len(args) == 2 {
						var idx int
						_, _ = fmt.Sscanf(args[1], "%d", &idx)
						p["index"] = idx
					} else if cmd.Flags().Changed("index") {
						p["index"] = sessMoveIndex
					}
					if sessMoveBefore != "" {
						p["before"] = sessMoveBefore
					}
					if sessMoveAfter != "" {
						p["after"] = sessMoveAfter
					}
					return callSimple(cmd, gf, "session.move", p)
				},
			}
			sessMoveCmd.Flags().StringVar(&sessMoveBefore, "before", "", "move immediately before session S")
			sessMoveCmd.Flags().StringVar(&sessMoveAfter, "after", "", "move immediately after session S")
			sessMoveCmd.Flags().IntVar(&sessMoveIndex, "index", 0, "move to one-based position N")
			c.AddCommand(sessInspectCmd, sessMoveCmd)
		case "window":
			var winNewSess, winNewHost, winNewCwd, winNewShell string
			var winNewEnv []string
			var winNewKeepOpen, winNewInteractive, winNewFocus, winNewJSON bool
			winNewCmd := &cobra.Command{
				Use:   "new [LABEL]",
				Short: "Create a new window",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = winNewJSON
					resolveShadowedHost(gf, &winNewHost, "window")
					blk := map[string]any{"flavor": brand.FlavorTerminalShell}
					if winNewCwd != "" {
						blk["cwd"] = winNewCwd
					}
					if winNewKeepOpen {
						blk["keep_open"] = true
					}
					if winNewShell != "" {
						blk["shell"] = winNewShell
					}
					if winNewInteractive {
						blk["interactive"] = true
					}
					if len(winNewEnv) > 0 {
						blk["env"] = winNewEnv
					}
					p := map[string]any{"layout": map[string]any{"block": blk}}
					if len(args) == 1 {
						p["window_label"] = args[0]
					}
					if winNewSess != "" {
						p["session_id"] = winNewSess
					}
					if winNewHost != "" {
						p["host"] = winNewHost
					}
					if cmd.Flags().Changed("focus") {
						p["focus"] = winNewFocus
					}
					return callSimple(cmd, gf, "session.new_window", p)
				},
			}
			winNewCmd.Flags().StringVarP(&winNewSess, "session", "s", "", "use session SESSION")
			winNewCmd.Flags().StringVar(&winNewHost, "host", "", "run the block on HOST")
			winNewCmd.Flags().StringVarP(&winNewCwd, "cwd", "c", "", "start the terminal in directory DIR")
			winNewCmd.Flags().BoolVar(&winNewKeepOpen, "keep-open", false, "keep the terminal open after its command exits")
			winNewCmd.Flags().StringVar(&winNewShell, "shell", "", "run COMMAND through SHELL's login environment")
			winNewCmd.Flags().BoolVar(&winNewInteractive, "interactive", false, "also read the shell's interactive startup files")
			winNewCmd.Flags().StringArrayVar(&winNewEnv, "env", nil, "set NAME=VALUE, or copy NAME from this shell")
			winNewCmd.Flags().BoolVar(&winNewFocus, "focus", true, "make the new window active")
			winNewCmd.Flags().BoolVar(&winNewJSON, "json", false, "output the created window as JSON")

			var winInspectSess string
			var winInspectJSON bool
			winInspectCmd := &cobra.Command{
				Use:   "inspect WINDOW",
				Short: "Inspect a window",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = winInspectJSON
					p := map[string]any{"window_id": args[0]}
					if winInspectSess != "" {
						p["session_id"] = winInspectSess
					}
					return callSimple(cmd, gf, "session.view", p)
				},
			}
			winInspectCmd.Flags().StringVarP(&winInspectSess, "session", "s", "", "use session SESSION")
			winInspectCmd.Flags().BoolVar(&winInspectJSON, "json", false, "output window information as JSON")

			var winFocusSess string
			var winFocusWrap bool
			winFocusCmd := &cobra.Command{
				Use:   "focus WINDOW",
				Short: "Focus a window",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{"window_id": args[0]}
					if winFocusSess != "" {
						p["session_id"] = winFocusSess
					}
					if winFocusWrap {
						p["wrap"] = true
					}
					return callSimple(cmd, gf, "session.focus_window", p)
				},
			}
			winFocusCmd.Flags().StringVarP(&winFocusSess, "session", "s", "", "use session SESSION")
			winFocusCmd.Flags().BoolVar(&winFocusWrap, "wrap", false, "wrap next and prev at the ends")

			var winRenameSess string
			winRenameCmd := &cobra.Command{
				Use:   "rename WINDOW LABEL",
				Short: "Rename a window",
				Args:  cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{"window_id": args[0], "label": args[1]}
					if winRenameSess != "" {
						p["session_id"] = winRenameSess
					}
					return callSimple(cmd, gf, "session.set_window_label", p)
				},
			}
			winRenameCmd.Flags().StringVarP(&winRenameSess, "session", "s", "", "use session SESSION")

			var winCloseSess string
			winCloseCmd := &cobra.Command{
				Use:   "close WINDOW",
				Short: "Close a window",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{"window_id": args[0]}
					if winCloseSess != "" {
						p["session_id"] = winCloseSess
					}
					return callSimple(cmd, gf, "session.close_window", p)
				},
			}
			winCloseCmd.Flags().StringVarP(&winCloseSess, "session", "s", "", "use session SESSION")

			var winMoveBefore, winMoveAfter, winMoveTo, winMoveSess string
			var winMoveIndex int
			var winMoveFocus bool
			winMoveCmd := &cobra.Command{
				Use:   "move WINDOW [INDEX]",
				Short: "Reorder a window within a session",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					p := map[string]any{"window_id": args[0]}
					if len(args) == 2 {
						var idx int
						_, _ = fmt.Sscanf(args[1], "%d", &idx)
						p["index"] = idx
					} else if cmd.Flags().Changed("index") {
						p["index"] = winMoveIndex
					}
					if winMoveBefore != "" {
						p["before"] = winMoveBefore
					}
					if winMoveAfter != "" {
						p["after"] = winMoveAfter
					}
					if winMoveTo != "" {
						p["to_session_id"] = winMoveTo
					}
					if winMoveFocus {
						p["focus"] = true
					}
					if winMoveSess != "" {
						p["session_id"] = winMoveSess
					}
					return callSimple(cmd, gf, "session.move_window", p)
				},
			}
			winMoveCmd.Flags().StringVar(&winMoveBefore, "before", "", "move immediately before window W")
			winMoveCmd.Flags().StringVar(&winMoveAfter, "after", "", "move immediately after window W")
			winMoveCmd.Flags().IntVar(&winMoveIndex, "index", 0, "move to one-based position N")
			winMoveCmd.Flags().StringVar(&winMoveTo, "to", "", "move to SESSION, keeping the window's blocks running")
			winMoveCmd.Flags().BoolVar(&winMoveFocus, "focus", false, "with --to, make the window active in its new session")
			winMoveCmd.Flags().StringVarP(&winMoveSess, "session", "s", "", "use session SESSION")
			c.AddCommand(winNewCmd, winInspectCmd, winFocusCmd, winRenameCmd, winCloseCmd, winMoveCmd)
		case "block":
			var blockNewSess, blockNewWin, blockNewBlock, blockNewSplit, blockNewHost, blockNewLabel string
			var blockNewRatio float64
			var blockNewFocus, blockNewJSON bool
			blockNewCmd := &cobra.Command{
				Use:   "new FLAVOR [OPTIONS_JSON]",
				Short: "Create a new block",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					resolveShadowedHost(gf, &blockNewHost, "block")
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
					if blockNewWin != "" {
						payload["window_id"] = blockNewWin
					}
					if blockNewBlock != "" {
						payload["anchor_block_id"] = blockNewBlock
					}
					if blockNewSplit != "" {
						payload["split"] = blockNewSplit
					}
					if cmd.Flags().Changed("ratio") {
						payload["ratio"] = blockNewRatio
					}
					if blockNewHost != "" {
						payload["host"] = blockNewHost
					}
					if cmd.Flags().Changed("focus") {
						payload["focus"] = blockNewFocus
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
			blockNewCmd.Flags().StringVarP(&blockNewWin, "window", "w", "", "use window WINDOW")
			blockNewCmd.Flags().StringVarP(&blockNewBlock, "block", "b", "", "use BLOCK as the split anchor")
			blockNewCmd.Flags().StringVar(&blockNewSplit, "split", "", "place the new block in DIRECTION relative to the anchor")
			blockNewCmd.Flags().Float64Var(&blockNewRatio, "ratio", 50, "give the new block PCT percent of the split")
			blockNewCmd.Flags().StringVar(&blockNewHost, "host", "", "run the block on HOST")
			blockNewCmd.Flags().BoolVar(&blockNewFocus, "focus", true, "focus the new block")
			blockNewCmd.Flags().StringVar(&blockNewLabel, "label", "", "block label")
			blockNewCmd.Flags().BoolVar(&blockNewJSON, "json", false, "output JSON")

			var biSess, biWin string
			var biJSON bool
			biCmd := &cobra.Command{
				Use:   "inspect BLOCK",
				Short: "Inspect a block",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = biWin
					_ = biJSON
					p := map[string]any{"block_id": args[0]}
					if biSess != "" {
						p["session_id"] = biSess
					}
					return callSimple(cmd, gf, "session.describe_block", p)
				},
			}
			biCmd.Flags().StringVarP(&biSess, "session", "s", "", "use session SESSION")
			biCmd.Flags().StringVarP(&biWin, "window", "w", "", "use window WINDOW")
			biCmd.Flags().BoolVar(&biJSON, "json", false, "output block information as JSON")

			var bfSess, bfWin string
			bfCmd := &cobra.Command{
				Use:   "focus BLOCK",
				Short: "Focus a block",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bfWin
					p := map[string]any{"block_id": args[0]}
					if bfSess != "" {
						p["session_id"] = bfSess
					}
					return callSimple(cmd, gf, "session.focus_block", p)
				},
			}
			bfCmd.Flags().StringVarP(&bfSess, "session", "s", "", "use session SESSION")
			bfCmd.Flags().StringVarP(&bfWin, "window", "w", "", "use window WINDOW")

			var btJSON bool
			btCmd := &cobra.Command{
				Use:   "types",
				Short: "List available block creators and flavors",
				RunE: func(cmd *cobra.Command, _ []string) error {
					_ = btJSON
					return callSimple(cmd, gf, "block_creator.list", map[string]any{})
				},
			}
			btCmd.Flags().BoolVar(&btJSON, "json", false, "output block types as JSON")

			var bsSess, bsWin, bsBlock string
			var bsSubmit bool
			bsCmd := &cobra.Command{
				Use:   "send [BLOCK] TEXT",
				Short: "Send text to a block",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bsWin
					bid := bsBlock
					text := ""
					if bid != "" {
						text = args[0]
					} else if len(args) >= 2 {
						bid, text = args[0], args[1]
					} else {
						return fmt.Errorf("specify BLOCK and TEXT, or pass --block BLOCK TEXT")
					}
					p := map[string]any{"block_id": bid}
					if bsSess != "" {
						p["session_id"] = bsSess
					}
					if bsSubmit {
						p["method"] = "input"
						p["args"] = map[string]any{"parts": []map[string]any{{"paste": text}, {"key": "enter"}}}
					} else {
						p["method"] = "write"
						p["args"] = map[string]any{"data": text}
					}
					return callSimple(cmd, gf, "block.method", p)
				},
			}
			bsCmd.Flags().StringVarP(&bsBlock, "block", "b", "", "send to block BLOCK")
			bsCmd.Flags().BoolVar(&bsSubmit, "submit", false, "paste TEXT, then press Enter")
			bsCmd.Flags().StringVarP(&bsSess, "session", "s", "", "use session SESSION")
			bsCmd.Flags().StringVarP(&bsWin, "window", "w", "", "use window WINDOW")

			var bkSess, bkWin, bkBlock, bkAction string
			bkCmd := &cobra.Command{
				Use:   "send-key [BLOCK] KEY",
				Short: "Send a key press to a block",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bkWin
					bid := bkBlock
					key := ""
					if bid != "" {
						key = args[0]
					} else if len(args) >= 2 {
						bid, key = args[0], args[1]
					} else {
						return fmt.Errorf("specify BLOCK and KEY, or pass --block BLOCK KEY")
					}
					part := map[string]any{"key": key}
					if bkAction != "" {
						part["action"] = bkAction
					}
					p := map[string]any{"block_id": bid, "method": "input", "args": map[string]any{"parts": []map[string]any{part}}}
					if bkSess != "" {
						p["session_id"] = bkSess
					}
					return callSimple(cmd, gf, "block.method", p)
				},
			}
			bkCmd.Flags().StringVarP(&bkBlock, "block", "b", "", "send to block BLOCK")
			bkCmd.Flags().StringVarP(&bkSess, "session", "s", "", "use session SESSION")
			bkCmd.Flags().StringVarP(&bkWin, "window", "w", "", "use window WINDOW")
			bkCmd.Flags().StringVar(&bkAction, "action", "", "send one ACTION for each key: press, release, or repeat")

			var bcSess, bcWin, bcBlock, bcFormat string
			var bcTrim, bcUnwrap bool
			bcCmd := &cobra.Command{
				Use:   "capture [BLOCK]",
				Short: "Capture output from a block",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bcWin
					bid := bcBlock
					if len(args) == 1 {
						bid = args[0]
					}
					margs := map[string]any{"format": bcFormat}
					if bcTrim {
						margs["trim"] = true
					}
					if bcUnwrap {
						margs["unwrap"] = true
					}
					p := map[string]any{"block_id": bid, "method": "format", "args": margs}
					if bcSess != "" {
						p["session_id"] = bcSess
					}
					return callSimple(cmd, gf, "block.method", p)
				},
			}
			bcCmd.Flags().StringVarP(&bcBlock, "block", "b", "", "select block BLOCK")
			bcCmd.Flags().StringVarP(&bcSess, "session", "s", "", "use session SESSION")
			bcCmd.Flags().StringVarP(&bcWin, "window", "w", "", "use window WINDOW")
			bcCmd.Flags().StringVar(&bcFormat, "format", "text", "output FORMAT: text, html, or vt")
			bcCmd.Flags().BoolVar(&bcTrim, "trim", false, "remove trailing blank lines")
			bcCmd.Flags().BoolVar(&bcUnwrap, "unwrap", false, "join soft-wrapped lines")

			var bzSess, bzWin, bzBlock string
			var bzOn, bzOff bool
			bzCmd := &cobra.Command{
				Use:   "zoom [BLOCK]",
				Short: "Toggle zoom on a block",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bzWin
					bid := bzBlock
					if len(args) == 1 {
						bid = args[0]
					}
					p := map[string]any{"block_id": bid}
					if bzSess != "" {
						p["session_id"] = bzSess
					}
					if bzOn {
						p["zoomed"] = true
					} else if bzOff {
						p["zoomed"] = false
					}
					return callSimple(cmd, gf, "session.zoom_block", p)
				},
			}
			bzCmd.Flags().StringVarP(&bzBlock, "block", "b", "", "select block BLOCK")
			bzCmd.Flags().StringVarP(&bzSess, "session", "s", "", "use session SESSION")
			bzCmd.Flags().StringVarP(&bzWin, "window", "w", "", "use window WINDOW")
			bzCmd.Flags().BoolVar(&bzOn, "on", false, "enable zoom")
			bzCmd.Flags().BoolVar(&bzOff, "off", false, "disable zoom")

			var brSess, brWin string
			brCmd := &cobra.Command{
				Use:   "rename BLOCK LABEL",
				Short: "Rename a block",
				Args:  cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = brWin
					p := map[string]any{"block_id": args[0], "label": args[1]}
					if brSess != "" {
						p["session_id"] = brSess
					}
					return callSimple(cmd, gf, "session.set_block_label", p)
				},
			}
			brCmd.Flags().StringVarP(&brSess, "session", "s", "", "use session SESSION")
			brCmd.Flags().StringVarP(&brWin, "window", "w", "", "use window WINDOW")

			var bmSess, bmWin string
			var bmRatio float64
			bmCmd := &cobra.Command{
				Use:   "move BLOCK [TARGET]",
				Short: "Move a block to another window or split",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bmWin
					payload := map[string]any{"block_id": args[0]}
					if len(args) == 2 {
						payload["window_id"] = args[1]
					}
					if bmSess != "" {
						payload["session_id"] = bmSess
					}
					if cmd.Flags().Changed("ratio") {
						payload["ratio"] = bmRatio
					}
					return callSimple(cmd, gf, "session.move_block", payload)
				},
			}
			bmCmd.Flags().Float64Var(&bmRatio, "ratio", 50, "give the moved block PCT percent of the split")
			bmCmd.Flags().StringVarP(&bmSess, "session", "s", "", "use session SESSION")
			bmCmd.Flags().StringVarP(&bmWin, "window", "w", "", "use window WINDOW")

			var bswSess, bswWin string
			bswCmd := &cobra.Command{
				Use:   "swap BLOCK_A BLOCK_B",
				Short: "Swap two blocks",
				Args:  cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = bswWin
					p := map[string]any{"block_a": args[0], "block_b": args[1]}
					if bswSess != "" {
						p["session_id"] = bswSess
					}
					return callSimple(cmd, gf, "session.swap_blocks", p)
				},
			}
			bswCmd.Flags().StringVarP(&bswSess, "session", "s", "", "use session SESSION")
			bswCmd.Flags().StringVarP(&bswWin, "window", "w", "", "use window WINDOW")

			c.AddCommand(
				blockNewCmd,
				biCmd,
				bfCmd,
				btCmd,
				bsCmd,
				bkCmd,
				bcCmd,
				bzCmd,
				newBlockCallCmd(gf),
				brCmd,
				bmCmd,
				bswCmd,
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
			var ciJSON bool
			ciCmd := &cobra.Command{
				Use:   "inspect [CLIENT]",
				Short: "Inspect a connected client",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = ciJSON
					p := map[string]any{}
					if len(args) == 1 {
						p["client_id"] = args[0]
					}
					return callSimple(cmd, gf, "client.inspect", p)
				},
			}
			ciCmd.Flags().BoolVar(&ciJSON, "json", false, "output the client and its actions as JSON")
			c.AddCommand(ciCmd)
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
			var adJSON bool
			adCmd := &cobra.Command{
				Use:   "describe METHOD",
				Short: "Describe an API method schema",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					_ = adJSON
					doc, ok := schema.LookupMethod(args[0])
					if !ok {
						return fmt.Errorf("method not found: %s", args[0])
					}
					return printJSON(doc)
				},
			}
			adCmd.Flags().BoolVar(&adJSON, "json", false, "output the method description as JSON")
			c.AddCommand(adCmd)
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
	var sessRef, winRef string
	var ratio float64
	cmd := &cobra.Command{
		Use:   "move BLOCK [TARGET]",
		Short: "Move a pane to another window or position",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = winRef
			p := map[string]any{"block_id": args[0]}
			if len(args) == 2 {
				p["window_id"] = args[1]
			}
			if sessRef != "" {
				p["session_id"] = sessRef
			}
			if cmd.Flags().Changed("ratio") {
				p["ratio"] = ratio
			}
			return callSimple(cmd, gf, "session.move_block", p)
		},
	}
	cmd.Flags().Float64Var(&ratio, "ratio", 50, "give the moved block PCT percent of the split")
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "use session SESSION")
	cmd.Flags().StringVarP(&winRef, "window", "w", "", "use window WINDOW")
	return cmd
}

func newSwapCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, winRef string
	cmd := &cobra.Command{
		Use:   "swap BLOCK_A BLOCK_B",
		Short: "Swap two panes",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = winRef
			p := map[string]any{"block_a": args[0], "block_b": args[1]}
			if sessRef != "" {
				p["session_id"] = sessRef
			}
			return callSimple(cmd, gf, "session.swap_blocks", p)
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "use session SESSION")
	cmd.Flags().StringVarP(&winRef, "window", "w", "", "use window WINDOW")
	return cmd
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
	var progress bool
	var sessionRef string
	cmd := &cobra.Command{
		Use:   "cp SRC DST",
		Short: "Copy files and directories to or from a Portal server (prefix remote paths with :)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = progress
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
	cmd.Flags().BoolVar(&progress, "progress", false, "show how far the copy has got, on standard error")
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
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "actions",
		Short: "List client actions exposed by block methods",
		RunE: func(cmd *cobra.Command, _ []string) error {
			crs, err := schema.Creators()
			if err != nil {
				return err
			}
			type actionKeyEntry struct {
				Key   string          `json:"key"`
				Args  json.RawMessage `json:"args,omitempty"`
				Title string          `json:"title,omitempty"`
			}
			type actionEntry struct {
				Name        string           `json:"name"`
				Kind        string           `json:"kind"`
				Title       string           `json:"title,omitempty"`
				Description string           `json:"description,omitempty"`
				Category    string           `json:"category,omitempty"`
				Keywords    string           `json:"keywords,omitempty"`
				Args        json.RawMessage  `json:"args,omitempty"`
				Keys        []actionKeyEntry `json:"keys,omitempty"`
			}
			var actions []actionEntry
			for _, cr := range crs {
				var parsed struct {
					Methods map[string]struct {
						Description string          `json:"description"`
						InputSchema json.RawMessage `json:"input_schema"`
						Actions     []struct {
							Name        string `json:"name"`
							Title       string `json:"title"`
							Description string `json:"description"`
							Category    string `json:"category"`
							Keywords    string `json:"keywords"`
						} `json:"actions"`
					} `json:"methods"`
					Keys []struct {
						Key    string          `json:"key"`
						Action string          `json:"action"`
						Args   json.RawMessage `json:"args,omitempty"`
						Title  string          `json:"title,omitempty"`
					} `json:"keys"`
				}
				if json.Unmarshal(cr.API, &parsed) != nil {
					continue
				}
				keysByAction := map[string][]actionKeyEntry{}
				for _, k := range parsed.Keys {
					keysByAction[k.Action] = append(keysByAction[k.Action], actionKeyEntry{
						Key:   k.Key,
						Args:  k.Args,
						Title: k.Title,
					})
				}
				var names []string
				for n := range parsed.Methods {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					m := parsed.Methods[n]
					if len(m.Actions) > 0 {
						for _, a := range m.Actions {
							an := a.Name
							if an == "" {
								an = n
							}
							ks := keysByAction[an]
							if len(ks) == 0 {
								ks = keysByAction[n]
							}
							actions = append(actions, actionEntry{
								Name:        cr.Name + "." + an,
								Kind:        "block",
								Title:       a.Title,
								Description: a.Description,
								Category:    a.Category,
								Keywords:    a.Keywords,
								Keys:        ks,
							})
						}
					} else {
						actions = append(actions, actionEntry{
							Name:        cr.Name + "." + n,
							Kind:        "block",
							Description: m.Description,
							Args:        m.InputSchema,
							Keys:        keysByAction[n],
						})
					}
				}
			}
			sort.Slice(actions, func(i, j int) bool { return actions[i].Name < actions[j].Name })
			if asJSON {
				return printJSON(map[string]any{"actions": actions})
			}
			for _, a := range actions {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", a.Name, a.Description)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output actions as JSON")
	return cmd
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
	var hostsJSON bool
	cmd := &cobra.Command{
		Use:   "hosts",
		Short: "Manage saved remote hosts",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = hostsJSON
			return callSimple(cmd, gf, "hosts.list", map[string]any{})
		},
	}
	cmd.Flags().BoolVar(&hostsJSON, "json", false, "output the hosts as JSON")
	var editLabel string
	var editAddr string
	var editUser string
	var editEndpoints []string
	var editIcon string
	editCmd := &cobra.Command{
		Use:   "edit ID",
		Short: "Edit a saved host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if editLabel == "" && editAddr == "" && editUser == "" && len(editEndpoints) == 0 && !cmd.Flags().Changed("icon") {
				return fmt.Errorf("specify at least one of --label, --address, --endpoint, --icon, or --user")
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
					ID        string            `json:"id"`
					Label     string            `json:"label"`
					Address   string            `json:"address"`
					Endpoints []string          `json:"endpoints,omitempty"`
					Icon      string            `json:"icon,omitempty"`
					User      string            `json:"user"`
					Options   map[string]string `json:"options"`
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
					if len(editEndpoints) > 0 {
						h.Endpoints = editEndpoints
						if h.Address == "" {
							h.Address = editEndpoints[0]
						}
					}
					if cmd.Flags().Changed("icon") {
						h.Icon = editIcon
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
	editCmd.Flags().StringArrayVar(&editEndpoints, "endpoint", nil, "reach the host at ENDPOINT (repeatable, replaces all endpoints)")
	editCmd.Flags().StringVar(&editIcon, "icon", "", "show the icon NAME next to the host (empty removes it)")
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

	var listJSON bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List saved hosts",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = listJSON
			return callSimple(cmd, gf, "hosts.list", map[string]any{})
		},
	}
	listCmd.Flags().BoolVar(&listJSON, "json", false, "output the hosts as JSON")

	var addIcon string
	addCmd := &cobra.Command{
		Use:   "add ADDRESS",
		Short: "Add a saved host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := map[string]any{"address": args[0], "label": args[0]}
			if addIcon != "" {
				p["icon"] = addIcon
			}
			return callSimple(cmd, gf, "hosts.put", p)
		},
	}
	addCmd.Flags().StringVar(&addIcon, "icon", "", "show the icon NAME next to the host")

	cmd.AddCommand(
		listCmd,
		addCmd,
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
	var setupEntryOnly, setupDryRun, setupSystem, setupJSON bool
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Compile and install xterm-portal terminfo and SSH guard",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = setupEntryOnly
			_ = setupSystem
			if setupDryRun {
				if setupJSON {
					return printJSON(map[string]any{"dry_run": true, "installed": false})
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Would install xterm-portal terminfo and SSH guard.")
				return nil
			}
			if err := terminfo.Setup(dir); err != nil {
				return err
			}
			if setupJSON {
				return printJSON(map[string]any{"installed": true})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Installed xterm-portal terminfo and SSH guard.")
			return nil
		},
	}
	setupCmd.Flags().StringVar(&dir, "dir", "", "target terminfo directory")
	setupCmd.Flags().BoolVar(&setupEntryOnly, "entry-only", false, "install the entry alone")
	setupCmd.Flags().BoolVar(&setupDryRun, "dry-run", false, "report what would change without writing anything")
	setupCmd.Flags().BoolVar(&setupSystem, "system", false, "install the entry and the guard for every account on this machine")
	setupCmd.Flags().BoolVar(&setupJSON, "json", false, "output what the run did as JSON")

	var rmDryRun, rmSystem, rmJSON bool
	removeCmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the installed xterm-portal terminfo entry",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = rmSystem
			if rmDryRun {
				if rmJSON {
					return printJSON(map[string]any{"dry_run": true, "removed": false})
				}
				return nil
			}
			if err := terminfo.Remove(dir); err != nil {
				return err
			}
			if rmJSON {
				return printJSON(map[string]any{"removed": true})
			}
			return nil
		},
	}
	removeCmd.Flags().StringVar(&dir, "dir", "", "target terminfo directory")
	removeCmd.Flags().BoolVar(&rmDryRun, "dry-run", false, "report what would change without writing anything")
	removeCmd.Flags().BoolVar(&rmSystem, "system", false, "remove the guard that every account on this machine shares")
	removeCmd.Flags().BoolVar(&rmJSON, "json", false, "output what the run did as JSON")

	var hostLsJSON bool
	hostLsCmd := &cobra.Command{
		Use:   "ls",
		Short: "List hosts recorded with xterm-portal",
		RunE: func(cmd *cobra.Command, _ []string) error {
			hosts := terminfo.HostList()
			if hostLsJSON {
				return printJSON(map[string]any{"hosts": hosts})
			}
			for _, h := range hosts {
				fmt.Fprintln(cmd.OutOrStdout(), h)
			}
			return nil
		},
	}
	hostLsCmd.Flags().BoolVar(&hostLsJSON, "json", false, "output the list as JSON")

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
		hostLsCmd,
	)

	var statusJSON bool
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show xterm-portal terminfo install status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = statusJSON
			return printJSON(terminfo.Status())
		},
	}
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "output the report as JSON")

	cmd.AddCommand(
		statusCmd,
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
	var setupProject, setupDryRun, setupForce, setupSessionNaming, setupJSON bool
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Install the Portal skill guide into coding agent directories",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = setupProject
			_ = setupForce
			_ = setupSessionNaming
			if setupDryRun {
				if setupJSON {
					return printJSON(map[string]any{"dry_run": true, "paths": []string{}})
				}
				return nil
			}
			paths, err := skill.Setup(agent)
			if err != nil {
				return err
			}
			if setupJSON {
				return printJSON(map[string]any{"paths": paths})
			}
			for _, p := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	setupCmd.Flags().StringVar(&agent, "agent", "", "agent name (claude, codex, opencode, pi)")
	setupCmd.Flags().BoolVar(&setupProject, "project", false, "set up the current repository instead of your account")
	setupCmd.Flags().BoolVar(&setupDryRun, "dry-run", false, "report what would change without changing anything")
	setupCmd.Flags().BoolVar(&setupForce, "force", false, "replace a skill that Portal did not install")
	setupCmd.Flags().BoolVar(&setupSessionNaming, "session-naming", false, "tell agents to name the session after their task")
	setupCmd.Flags().BoolVar(&setupJSON, "json", false, "print the result as JSON")

	var rmProject, rmDryRun, rmJSON bool
	removeCmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the Portal skill guide from coding agent directories",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = rmProject
			if rmDryRun {
				if rmJSON {
					return printJSON(map[string]any{"dry_run": true, "paths": []string{}})
				}
				return nil
			}
			paths, err := skill.Remove(agent)
			if err != nil {
				return err
			}
			if rmJSON {
				return printJSON(map[string]any{"paths": paths})
			}
			for _, p := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	removeCmd.Flags().StringVar(&agent, "agent", "", "agent name (claude, codex, opencode, pi)")
	removeCmd.Flags().BoolVar(&rmProject, "project", false, "remove from the current repository instead of your account")
	removeCmd.Flags().BoolVar(&rmDryRun, "dry-run", false, "report what would change without changing anything")
	removeCmd.Flags().BoolVar(&rmJSON, "json", false, "print the result as JSON")

	var stProject, stJSON bool
	stCmd := &cobra.Command{
		Use:   "status",
		Short: "Show skill installation status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = stProject
			_ = stJSON
			return printJSON(skill.Status())
		},
	}
	stCmd.Flags().BoolVar(&stProject, "project", false, "report on the current repository instead of your account")
	stCmd.Flags().BoolVar(&stJSON, "json", false, "print the report as JSON")

	cmd.AddCommand(
		stCmd,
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
	var (
		allowAnonymous        bool
		configPath            string
		elevated              bool
		envVars               []string
		extraListen           []string
		asJSON                bool
		logFormat             string
		logLevel              string
		logMaxSize            string
		maxBlocks             int
		maxPanes              int
		maxSessions           int
		maxWindows            int
		doRestore             bool
		socketMode            string
		stateDir              string
		tailnetAllowIdent     bool
		tailscaleMode         bool
		tailscaleAdvTag       string
		tailscaleAllowMembers bool
		tailscaleAuthKeyFile  string
		tailscaleControlURL   string
		tailscaleHostname     string
		tailscaledSocket      string
		wsOriginPatterns      []string
	)
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the Portal server in the background",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = elevated
			_ = envVars
			_ = extraListen
			_ = allowAnonymous
			_ = configPath
			_ = logFormat
			_ = logLevel
			_ = logMaxSize
			_ = maxBlocks
			_ = maxPanes
			_ = maxSessions
			_ = maxWindows
			_ = doRestore
			_ = socketMode
			_ = stateDir
			_ = tailnetAllowIdent
			_ = tailscaleMode
			_ = tailscaleAdvTag
			_ = tailscaleAllowMembers
			_ = tailscaleAuthKeyFile
			_ = tailscaleControlURL
			_ = tailscaleHostname
			_ = tailscaledSocket
			_ = wsOriginPatterns
			_, sock := transport.ParseEndpoint(gf.endpoint())
			if err := autostartServer(sock); err != nil {
				return err
			}
			if asJSON {
				return printJSON(map[string]any{"endpoint": "unix://" + sock, "started": true})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&allowAnonymous, "allow-anonymous", false, "admit anonymous callers on plain TCP listeners")
	cmd.Flags().StringVar(&configPath, "config", "", "read the config file at PATH")
	cmd.Flags().BoolVar(&elevated, "elevated", false, "keep the administrator rights of a terminal")
	cmd.Flags().StringArrayVar(&envVars, "env", nil, "pass environment variable NAME or NAME=VALUE")
	cmd.Flags().StringArrayVar(&extraListen, "extra-listen", nil, "also listen on an extra endpoint")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output server information as JSON")
	cmd.Flags().StringVar(&logFormat, "log-format", "text", "write server logs as FORMAT: text or json")
	cmd.Flags().StringVar(&logLevel, "log-level", "info", "log at LEVEL and above")
	cmd.Flags().StringVar(&logMaxSize, "log-max-size", "", "limit the active detached log to SIZE")
	cmd.Flags().IntVar(&maxBlocks, "max-blocks", 0, "refuse new blocks once the server holds N")
	cmd.Flags().IntVar(&maxPanes, "max-panes", 0, "refuse new panes once a window holds N")
	cmd.Flags().IntVar(&maxSessions, "max-sessions", 0, "refuse new sessions once the server holds N")
	cmd.Flags().IntVar(&maxWindows, "max-windows", 0, "refuse new windows once a session holds N")
	cmd.Flags().BoolVar(&doRestore, "restore", true, "restore the saved sessions")
	cmd.Flags().StringVar(&socketMode, "socket-mode", "", "set Unix socket permissions to MODE")
	cmd.Flags().StringVar(&stateDir, "state-dir", "", "store persistent server state below DIR")
	cmd.Flags().BoolVar(&tailnetAllowIdent, "tailnet-allow-identified", false, "admit every identified tailnet caller")
	cmd.Flags().BoolVar(&tailscaleMode, "tailscale", false, "also serve the API over the tailnet")
	cmd.Flags().StringVar(&tailscaleAdvTag, "tailscale-advertise-tag", "", "advertise ACL TAG when --tailscale enrolls")
	cmd.Flags().BoolVar(&tailscaleAllowMembers, "tailscale-allow-tailnet-members", false, "allow any tailnet member permitted by ACLs")
	cmd.Flags().StringVar(&tailscaleAuthKeyFile, "tailscale-auth-key-file", "", "enroll --tailscale with the auth key read from FILE")
	cmd.Flags().StringVar(&tailscaleControlURL, "tailscale-control-url", "", "register the tailnet node with control server URL")
	cmd.Flags().StringVar(&tailscaleHostname, "tailscale-hostname", "", "tailnet device NAME for --tailscale")
	cmd.Flags().StringVar(&tailscaledSocket, "tailscaled-socket", "", "use the tailscaled LocalAPI socket at PATH")
	cmd.Flags().StringArrayVar(&wsOriginPatterns, "websocket-origin-pattern", nil, "allow browser WebSockets from cross-origin PATTERN")
	return cmd
}

func newServerDevicePolicyCmd(gf *GlobalFlags) *cobra.Command {
	return newM4ServerDevicePolicyCmd(gf)
}

func newServerLogsCmd(gf *GlobalFlags) *cobra.Command {
	var (
		follow   bool
		stateDir string
		lines    int
		all      bool
	)
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Show server logs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = follow
			dir := stateDir
			if dir == "" {
				dir = transport.StateDir()
			}
			p := filepath.Join(dir, "server.log")
			data, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("no server log at %s", p)
			}
			if !all && lines > 0 {
				parts := strings.Split(string(data), "\n")
				if len(parts) > lines+1 {
					data = []byte(strings.Join(parts[len(parts)-lines-1:], "\n"))
				}
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().BoolVar(&follow, "follow", false, "follow appended log output until the server stops")
	cmd.Flags().StringVar(&stateDir, "state-dir", "", "read server logs below DIR")
	cmd.Flags().IntVarP(&lines, "lines", "n", 200, "show the newest N log lines")
	cmd.Flags().BoolVar(&all, "all", false, "show the entire available detached log")
	return cmd
}

func newServerTailscaleCmd(gf *GlobalFlags) *cobra.Command {
	return newM4ServerTailscaleCmd(gf)
}

func resolveShadowedHost(gf *GlobalFlags, localHost *string, subcmd string) {
	if gf.Host != "" || *localHost == "" {
		return
	}
	v := *localHost
	if strings.HasPrefix(v, "unix://") || strings.HasPrefix(v, "tcp://") ||
		strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") ||
		strings.HasPrefix(v, "named_pipe://") {
		gf.Host = v
		*localHost = ""
		return
	}
	// If --host appeared before the subcommand token in os.Args, it was meant
	// for the root persistent --host flag rather than the local block/window flag.
	subIdx, hostIdx := -1, -1
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		if hostIdx < 0 && (arg == "--host" || strings.HasPrefix(arg, "--host=")) {
			hostIdx = i
		}
		if subIdx < 0 && arg == subcmd {
			subIdx = i
			break
		}
	}
	if hostIdx >= 0 && subIdx >= 0 && hostIdx < subIdx {
		gf.Host = v
		*localHost = ""
	}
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
	var callSession, callWin, callBlock string
	cmd := &cobra.Command{
		Use:   "call [BLOCK] METHOD [JSON]",
		Short: "Call a block method directly",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = callWin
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
	cmd.Flags().StringVarP(&callWin, "window", "w", "", "use window WINDOW")
	cmd.Flags().StringVarP(&callBlock, "block", "b", "", "block ID or label")
	return cmd
}

func newServerInstallCmd(gf *GlobalFlags) *cobra.Command {
	var dir, label, channel string
	var dryRun, user, asJSON, pkg, yes bool
	cmd := &cobra.Command{
		Use:   "install [TARGET]",
		Short: "Install the Portal server service unit",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = user
			_ = asJSON
			_ = pkg
			_ = label
			_ = channel
			_ = yes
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
	cmd.Flags().BoolVar(&user, "user", false, "start the server when you sign in and stop it when you sign out")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output what the command did as JSON")
	cmd.Flags().BoolVar(&pkg, "package", false, "over ssh, install the package for the whole machine")
	cmd.Flags().StringVar(&label, "label", "", "over ssh, add the machine to your hosts as LABEL")
	cmd.Flags().StringVar(&channel, "channel", "", "over ssh, install from release channel NAME")
	cmd.Flags().BoolVar(&yes, "yes", false, "over ssh, answer yes to every question")
	return cmd
}

func newServerUninstallCmd(gf *GlobalFlags) *cobra.Command {
	var dir string
	var user, asJSON, yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall the Portal server service unit",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = user
			_ = asJSON
			_ = yes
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
	cmd.Flags().BoolVar(&user, "user", false, "undo a server install --user")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output what the command did as JSON")
	cmd.Flags().BoolVar(&yes, "yes", false, "over ssh, answer yes to every question")
	return cmd
}
