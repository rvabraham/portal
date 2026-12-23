package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/ids"
)

func buildTerminalOptions(cwd, shell string, interactive bool, envVars []string, command []string) map[string]any {
	opts := map[string]any{}
	if cwd != "" {
		opts["cwd"] = cwd
	}
	if shell != "" {
		opts["shell"] = shell
	}
	if interactive {
		opts["interactive"] = true
	}
	if len(command) > 0 {
		opts["command"] = command
	}
	if len(envVars) > 0 {
		envMap := map[string]any{}
		for _, kv := range envVars {
			if k, v, ok := strings.Cut(kv, "="); ok {
				envMap[k] = v
			} else if v, exists := os.LookupEnv(kv); exists {
				envMap[kv] = v
			}
		}
		if len(envMap) > 0 {
			opts["env"] = envMap
		}
	}
	return opts
}

func newNewCmd(gf *GlobalFlags) *cobra.Command {
	var cwd, shell, windowLabel string
	var interactive, keepOpen, asJSON bool
	var envVars []string
	cmd := &cobra.Command{
		Use:   "new [LABEL] [-- COMMAND...]",
		Short: "Create a session",
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			var label string
			var command []string
			if dash >= 0 {
				if dash > 0 {
					label = args[0]
				}
				command = args[dash:]
			} else if len(args) > 0 {
				label = args[0]
			}
			opts := buildTerminalOptions(cwd, shell, interactive, envVars, command)
			if keepOpen {
				opts["exit"] = map[string]any{"on_completion": false}
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			payload := map[string]any{
				"label": label,
				"initial_windows": []map[string]any{{
					"window_label": windowLabel,
					"layout": map[string]any{
						"block": map[string]any{
							"flavor":  brand.FlavorTerminalShell,
							"options": opts,
						},
					},
				}},
			}
			var res map[string]any
			if err := c.Call(ctx, "session.create", payload, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			fmt.Fprintln(cmd.OutOrStdout(), res["session_id"])
			return nil
		},
	}
	cmd.Flags().StringVarP(&cwd, "cwd", "c", "", "start the terminal in directory DIR")
	cmd.Flags().BoolVar(&keepOpen, "keep-open", false, "keep the terminal open after its command exits")
	cmd.Flags().StringVar(&shell, "shell", "", "shell to run COMMAND through (none starts directly)")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "also read interactive shell startup files")
	cmd.Flags().StringArrayVar(&envVars, "env", nil, "set NAME=VALUE or copy NAME from this shell")
	cmd.Flags().StringVar(&windowLabel, "window", "", "label the first window")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output the created session as JSON")
	return cmd
}

func newLsCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON, quiet, short bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List sessions",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res struct {
				Sessions []struct {
					SessionID string `json:"session_id"`
					Label     string `json:"label"`
				} `json:"sessions"`
			}
			if err := c.Call(ctx, "session.list", nil, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			for _, s := range res.Sessions {
				id := s.SessionID
				if short {
					id = ids.Short(id)
				}
				if quiet {
					fmt.Fprintln(cmd.OutOrStdout(), id)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", id, s.Label)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output sessions as JSON")
	cmd.Flags().BoolVarP(&quiet, "quiet", "q", false, "print IDs only")
	cmd.Flags().BoolVar(&short, "short", true, "show short IDs")
	return cmd
}

func newKillCmd(gf *GlobalFlags) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "kill [SESSION...]",
		Short: "Kill sessions",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			if err := c.Call(ctx, "session.attach_all", map[string]any{"event_scope": "session"}, &map[string]any{}); err != nil {
				return err
			}
			var targets []string
			if all {
				var list struct {
					Sessions []struct {
						SessionID string `json:"session_id"`
					} `json:"sessions"`
				}
				if err := c.Call(ctx, "session.list", nil, &list); err != nil {
					return err
				}
				for _, s := range list.Sessions {
					targets = append(targets, s.SessionID)
				}
			} else {
				for _, ref := range args {
					sid, err := resolveSessionID(ctx, c, ref)
					if err != nil {
						return err
					}
					targets = append(targets, sid)
				}
			}
			for _, sid := range targets {
				if err := c.Call(ctx, "session.destroy", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "kill all sessions")
	return cmd
}

func newSessionCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "session", Short: "Manage sessions"}
	cmd.AddCommand(newNewCmd(gf), newLsCmd(gf), newKillCmd(gf))
	cmd.AddCommand(&cobra.Command{
		Use:   "rename SESSION LABEL",
		Short: "Rename a session",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, args[0])
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			return c.Call(ctx, "session.set_label", map[string]any{"session_id": sid, "label": args[1]}, &map[string]any{})
		},
	})
	return cmd
}

func newWindowCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "window", Short: "Manage windows"}
	var sessRef string
	var all, quiet, short, asJSON bool
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List windows in a session",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = all
			_ = quiet
			_ = short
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
			var res map[string]any
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res["view"])
			}
			return printJSON(res["view"])
		},
	}
	ls.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	ls.Flags().BoolVarP(&all, "all", "a", false, "list windows from every session")
	ls.Flags().BoolVarP(&quiet, "quiet", "q", false, "print IDs only")
	ls.Flags().BoolVar(&short, "short", true, "show short IDs")
	ls.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	cmd.AddCommand(ls)
	return cmd
}

func newBlockCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "block", Short: "Manage blocks"}
	var sessRef, winRef string
	var asJSON, all, local, quiet, short bool
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List blocks in a session",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = winRef
			_ = all
			_ = local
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
			var res struct {
				Blocks []struct {
					BlockID     string `json:"block_id"`
					Label       string `json:"label"`
					CreatorName string `json:"creator_name"`
					Placement   string `json:"placement"`
				} `json:"blocks"`
			}
			if err := c.Call(ctx, "session.list_blocks", map[string]any{"session_id": sid}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			for _, b := range res.Blocks {
				id := b.BlockID
				if short {
					id = ids.Short(id)
				}
				if quiet {
					fmt.Fprintln(cmd.OutOrStdout(), id)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\n", id, b.Label, b.CreatorName, b.Placement)
				}
			}
			return nil
		},
	}
	ls.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")
	ls.Flags().StringVarP(&winRef, "window", "w", "", "window ID or label")
	ls.Flags().BoolVarP(&all, "all", "a", false, "list blocks from every session")
	ls.Flags().BoolVar(&local, "local", false, "only list blocks running on this host")
	ls.Flags().BoolVarP(&quiet, "quiet", "q", false, "print IDs only")
	ls.Flags().BoolVar(&short, "short", true, "show short IDs")
	ls.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	var closeSess, closeWin string
	closeCmd := &cobra.Command{
		Use:   "close BLOCK",
		Short: "Close a block",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = closeWin
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, closeSess, args[0])
			if err != nil {
				return err
			}
			return c.Call(ctx, "block.close", map[string]any{"session_id": sid, "block_id": bid}, &map[string]any{})
		},
	}
	closeCmd.Flags().StringVarP(&closeSess, "session", "s", "", "use session SESSION")
	closeCmd.Flags().StringVarP(&closeWin, "window", "w", "", "use window WINDOW")
	descCmd := &cobra.Command{
		Use:   "describe BLOCK",
		Short: "Describe a block",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, bid, err := resolveBlock(ctx, c, "", args[0])
			if err != nil {
				return err
			}
			var res map[string]any
			if err := c.Call(ctx, "session.describe_block", map[string]any{"session_id": sid, "block_id": bid}, &res); err != nil {
				return err
			}
			return printJSON(res)
		},
	}
	cmd.AddCommand(ls, closeCmd, descCmd)
	return cmd
}

func newClientCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "client", Short: "Manage clients"}
	var asJSON, all, quiet, short bool
	var sessRef string
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List connected clients",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = all
			_ = quiet
			_ = short
			_ = sessRef
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res struct {
				Clients []json.RawMessage `json:"clients"`
			}
			if err := c.Call(ctx, "client.list", nil, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			for _, raw := range res.Clients {
				fmt.Fprintln(cmd.OutOrStdout(), string(raw))
			}
			return nil
		},
	}
	ls.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	ls.Flags().BoolVarP(&all, "all", "a", false, "list clients from every session")
	ls.Flags().BoolVarP(&quiet, "quiet", "q", false, "print IDs only")
	ls.Flags().BoolVar(&short, "short", true, "show short IDs")
	ls.Flags().StringVarP(&sessRef, "session", "s", "", "use session SESSION")
	cmd.AddCommand(ls)
	return cmd
}
