package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
)

func directionAndSide(dir string) (string, string, error) {
	switch strings.ToLower(dir) {
	case "right", "r":
		return "horizontal", "after", nil
	case "left", "l":
		return "horizontal", "before", nil
	case "below", "down", "d":
		return "vertical", "after", nil
	case "above", "up", "u":
		return "vertical", "before", nil
	default:
		return "", "", fmt.Errorf("invalid split direction %q (use right, left, above, or below)", dir)
	}
}

func newRunCmd(gf *GlobalFlags) *cobra.Command {
	var split, sessRef, winRef, blockRef, cwd, shell, label string
	var ratioPct int
	var interactive, focus, asJSON, wait bool
	var envVars []string
	cmd := &cobra.Command{
		Use:   "run [flags] -- COMMAND...",
		Short: "Run a command in a new terminal block",
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			var command []string
			if dash >= 0 {
				command = args[dash:]
			} else {
				command = args
			}
			if len(command) == 0 {
				return fmt.Errorf("command is required")
			}
			opts := buildTerminalOptions(cwd, shell, interactive, envVars, command)
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			sid, err := resolveSessionID(ctx, c, sessRef)
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			layout := map[string]any{
				"block": map[string]any{
					"flavor":  brand.FlavorTerminalShell,
					"options": opts,
					"label":   label,
				},
			}
			var blockID string
			var res map[string]any
			if split != "" {
				dir, side, err := directionAndSide(split)
				if err != nil {
					return err
				}
				payload := map[string]any{
					"session_id": sid,
					"direction":  dir,
					"side":       side,
					"layout":     layout,
					"focus":      focus,
				}
				if ratioPct > 0 && ratioPct < 100 {
					payload["ratio"] = float64(ratioPct) / 100.0
				}
				if blockRef != "" {
					_, bid, err := resolveBlock(ctx, c, sid, blockRef)
					if err != nil {
						return err
					}
					payload["anchor_id"] = bid
				}
				if winRef != "" {
					payload["window_id"] = winRef
				}
				if err := c.Call(ctx, "session.new_split", payload, &res); err != nil {
					return err
				}
			} else {
				payload := map[string]any{
					"session_id": sid,
					"layout":     layout,
					"focus":      focus,
				}
				if err := c.Call(ctx, "session.new_window", payload, &res); err != nil {
					return err
				}
			}
			if bids, ok := res["block_ids"].([]any); ok && len(bids) > 0 {
				blockID, _ = bids[0].(string)
			}
			if asJSON {
				if err := printJSON(res); err != nil {
					return err
				}
			} else if blockID != "" {
				fmt.Fprintln(cmd.OutOrStdout(), blockID)
			}
			if wait && blockID != "" {
				return waitForBlockExit(cmd.Context(), c, blockID)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&split, "split", "", "place the new block in DIRECTION (right, left, above, below)")
	cmd.Flags().IntVar(&ratioPct, "ratio", 50, "give the new block PCT percent of the split")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "split anchor block")
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&winRef, "window", "w", "", "window ID")
	cmd.Flags().StringVarP(&cwd, "cwd", "c", "", "working directory")
	cmd.Flags().StringVar(&shell, "shell", "", "shell (none starts directly)")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "also read interactive shell startup files")
	cmd.Flags().StringArrayVar(&envVars, "env", nil, "set NAME=VALUE or copy NAME from this shell")
	cmd.Flags().StringVar(&label, "label", "", "block label")
	cmd.Flags().BoolVar(&focus, "focus", true, "focus the new block")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output creation result as JSON")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the terminal child to exit")
	return cmd
}

func newSplitCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, blockRef, cwd, shell, label, splitFlag string
	var ratioPct int
	var focus, asJSON bool
	cmd := &cobra.Command{
		Use:   "split [DIRECTION]",
		Short: "Split the focused block",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirArg := "right"
			if splitFlag != "" {
				dirArg = splitFlag
			} else if len(args) > 0 {
				dirArg = args[0]
			}
			dir, side, err := directionAndSide(dirArg)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, anchor, err := resolveBlock(ctx, c, sessRef, blockRef)
			if err != nil {
				return err
			}
			payload := map[string]any{
				"session_id": sid,
				"anchor_id":  anchor,
				"direction":  dir,
				"side":       side,
				"focus":      focus,
				"layout": map[string]any{
					"block": map[string]any{
						"flavor":  brand.FlavorTerminalShell,
						"options": buildTerminalOptions(cwd, shell, false, nil, nil),
						"label":   label,
					},
				},
			}
			if ratioPct > 0 && ratioPct < 100 {
				payload["ratio"] = float64(ratioPct) / 100.0
			}
			var res map[string]any
			if err := c.Call(ctx, "session.new_split", payload, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			if bids, ok := res["block_ids"].([]any); ok && len(bids) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), bids[0])
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "anchor block")
	cmd.Flags().StringVar(&splitFlag, "split", "", "split direction (right, left, above, below)")
	cmd.Flags().IntVar(&ratioPct, "ratio", 50, "split ratio percentage")
	cmd.Flags().StringVarP(&cwd, "cwd", "c", "", "working directory")
	cmd.Flags().StringVar(&shell, "shell", "", "shell")
	cmd.Flags().StringVar(&label, "label", "", "block label")
	cmd.Flags().BoolVar(&focus, "focus", true, "focus the new block")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

func newSendCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, blockRef string
	var newline bool
	cmd := &cobra.Command{
		Use:   "send TEXT",
		Short: "Send input to a terminal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data := args[0]
			if newline {
				data += "\n"
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, sessRef, blockRef)
			if err != nil {
				return err
			}
			return c.Call(ctx, brand.CreatorTerminal+".write", map[string]any{
				"session_id": sid,
				"block_id":   bid,
				"args": map[string]any{
					"data": data,
				},
			}, &map[string]any{})
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "block ID or label")
	cmd.Flags().BoolVar(&newline, "newline", false, "append newline")
	return cmd
}

func newSendKeyCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, blockRef string
	cmd := &cobra.Command{
		Use:   "send-key KEY...",
		Short: "Send key presses to a terminal",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parts := make([]map[string]any, 0, len(args))
			for _, k := range args {
				parts = append(parts, map[string]any{"key": k})
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, sessRef, blockRef)
			if err != nil {
				return err
			}
			return c.Call(ctx, brand.CreatorTerminal+".input", map[string]any{
				"session_id": sid,
				"block_id":   bid,
				"args": map[string]any{
					"parts": parts,
				},
			}, &map[string]any{})
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "block ID or label")
	return cmd
}

func newCaptureCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, blockRef, format string
	var unwrap, trim bool
	cmd := &cobra.Command{
		Use:   "capture",
		Short: "Print a terminal's screen and scrollback",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, sessRef, blockRef)
			if err != nil {
				return err
			}
			var res struct {
				Content string `json:"content"`
				Text    string `json:"text"`
				Data    string `json:"data"`
			}
			if err := c.Call(ctx, brand.CreatorTerminal+".format", map[string]any{
				"session_id": sid,
				"block_id":   bid,
				"args": map[string]any{
					"format": format,
					"unwrap": unwrap,
					"trim":   trim,
				},
			}, &res); err != nil {
				return err
			}
			out := res.Content
			if out == "" {
				if res.Text != "" {
					out = res.Text
				} else {
					out = res.Data
				}
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), out)
			return err
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "block ID or label")
	cmd.Flags().StringVar(&format, "format", "text", "output format (text, vt, html)")
	cmd.Flags().BoolVar(&unwrap, "unwrap", false, "unwrap soft-wrapped lines")
	cmd.Flags().BoolVar(&trim, "trim", false, "trim trailing blank lines")
	return cmd
}

func newFocusCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef string
	cmd := &cobra.Command{
		Use:   "focus TARGET",
		Short: "Focus a block or window",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			if strings.HasPrefix(args[0], "window:") {
				sid, err := resolveSessionID(ctx, c, sessRef)
				if err != nil {
					return err
				}
				if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
					return err
				}
				return c.Call(ctx, "session.focus_window", map[string]any{"session_id": sid, "window_id": args[0]}, &map[string]any{})
			}
			sid, bid, err := resolveBlock(ctx, c, sessRef, args[0])
			if err != nil {
				return err
			}
			return c.Call(ctx, "session.focus_block", map[string]any{"session_id": sid, "block_id": bid}, &map[string]any{})
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	return cmd
}

func newZoomCmd(gf *GlobalFlags) *cobra.Command {
	var sessRef, blockRef string
	cmd := &cobra.Command{
		Use:   "zoom",
		Short: "Toggle zoom on a block",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, sessRef, blockRef)
			if err != nil {
				return err
			}
			return c.Call(ctx, "session.zoom_block", map[string]any{"session_id": sid, "block_id": bid}, &map[string]any{})
		},
	}
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	cmd.Flags().StringVarP(&blockRef, "block", "b", "", "block ID or label")
	return cmd
}

func newWaitCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "wait BLOCK",
		Short: "Wait for a block to end",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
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
			return waitForBlockExit(ctx, c, bid)
		},
	}
}

func waitForBlockExit(ctx context.Context, c *client.Client, blockID string) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-c.Events():
			if !ok {
				return nil
			}
			var wrap struct {
				Type      string          `json:"type"`
				SessionID string          `json:"session_id"`
				Event     json.RawMessage `json:"event"`
			}
			if json.Unmarshal(ev.Payload, &wrap) != nil || wrap.Type != "session_event" {
				continue
			}
			var inner struct {
				Type     string `json:"type"`
				BlockID  string `json:"block_id"`
				Name     string `json:"name"`
				ExitCode *int   `json:"exit_code"`
				Payload  struct {
					ExitCode *int `json:"exit_code"`
				} `json:"payload"`
			}
			if json.Unmarshal(wrap.Event, &inner) != nil {
				continue
			}
			if inner.BlockID != blockID {
				continue
			}
			if inner.Type == "block_event" && inner.Name == "child_exited" {
				if inner.Payload.ExitCode != nil && *inner.Payload.ExitCode != 0 {
					os.Exit(*inner.Payload.ExitCode)
				}
				return nil
			}
			if inner.Type == "block_closed" {
				return nil
			}
		}
	}
}
