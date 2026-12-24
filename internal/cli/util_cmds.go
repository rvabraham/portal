package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
)

func newEventsCmd(gf *GlobalFlags) *cobra.Command {
	var scope, sessRef string
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "events",
		Short: "Stream server events as JSON lines",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = asJSON
			if all {
				scope = "all"
			}
			ctx := cmd.Context()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			if sessRef != "" && !all {
				sid, err := resolveSessionID(ctx, c, sessRef)
				if err != nil {
					return err
				}
				if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
					return err
				}
			} else if err := c.Call(ctx, "session.attach_all", map[string]any{"event_scope": scope}, &map[string]any{}); err != nil {
				return err
			}
			for {
				select {
				case <-ctx.Done():
					return nil
				case ev, ok := <-c.Events():
					if !ok {
						return nil
					}
					b, err := json.Marshal(ev)
					if err == nil {
						fmt.Fprintln(cmd.OutOrStdout(), string(b))
					}
				}
			}
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "all", "event scope (session or all)")
	cmd.Flags().StringVarP(&sessRef, "session", "s", "", "stream events for SESSION")
	cmd.Flags().BoolVar(&all, "all", false, "stream events from every session")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output events as JSON lines")
	return cmd
}

func newAPICmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "api", Short: "Inspect and call the server API"}
	var listJSON bool
	var listQuiet bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List server API methods",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res struct {
				Methods []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
				} `json:"methods"`
				BlockTypes []struct {
					Creator string `json:"creator"`
					Methods []struct {
						Name        string `json:"name"`
						Description string `json:"description"`
						Invoke      struct {
							Method string `json:"method"`
						} `json:"invoke"`
					} `json:"methods"`
				} `json:"block_types"`
			}
			if err := c.Call(ctx, "help.all", nil, &res); err != nil {
				return err
			}
			if listJSON {
				return printJSON(res)
			}
			for _, m := range res.Methods {
				if listQuiet {
					fmt.Fprintln(cmd.OutOrStdout(), m.Name)
				} else if m.Description != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", m.Name, m.Description)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), m.Name)
				}
			}
			for _, bt := range res.BlockTypes {
				for _, m := range bt.Methods {
					full := m.Invoke.Method
					if full == "" {
						full = bt.Creator + "." + m.Name
					}
					if listQuiet {
						fmt.Fprintln(cmd.OutOrStdout(), full)
					} else if m.Description != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", full, m.Description)
					} else {
						fmt.Fprintln(cmd.OutOrStdout(), full)
					}
				}
			}
			return nil
		},
	}
	listCmd.Flags().BoolVar(&listJSON, "json", false, "output full JSON schema document")
	listCmd.Flags().BoolVarP(&listQuiet, "quiet", "q", false, "print one method name per line")
	cmd.AddCommand(listCmd)
	var callSession string
	callCmd := &cobra.Command{
		Use:   "call METHOD [JSON]",
		Short: "Call an API method directly",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var payload json.RawMessage = json.RawMessage("{}")
			if len(args) == 2 {
				payload = json.RawMessage(args[1])
			}
			var obj map[string]any
			isObj := json.Unmarshal(payload, &obj) == nil && obj != nil

			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()

			if callSession != "" {
				sid, err := resolveSessionID(ctx, c, callSession)
				if err != nil {
					return err
				}
				if isObj {
					if existing, ok := obj["session_id"].(string); ok && existing != "" && existing != sid {
						return fmt.Errorf("args session_id %q does not match --session %q", existing, sid)
					}
					if _, ok := obj["session_id"]; !ok {
						obj["session_id"] = sid
						if b, merr := json.Marshal(obj); merr == nil {
							payload = b
						}
					}
				}
				if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
					return err
				}
			} else if isObj {
				if sid, ok := obj["session_id"].(string); ok && sid != "" {
					if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
						return err
					}
				}
			}

			var res any
			if err := c.Call(ctx, args[0], payload, &res); err != nil {
				return err
			}
			return printJSON(res)
		},
	}
	callCmd.Flags().StringVarP(&callSession, "session", "s", "", "use session SESSION")
	cmd.AddCommand(callCmd)
	return cmd
}

func newWhoamiCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show your identity and server info",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var res map[string]any
			if err := c.Call(ctx, "server.whoami", nil, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "client_id: %v\nhost_id: %v\n", res["client_id"], res["host_id"])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

func newVersionCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := map[string]any{
				"portal_version":   brand.PortalVersion,
				"parity_target":    brand.RexVersion,
				"api_revision":     brand.APIRevision,
				"api_min_revision": brand.APIMinRevision,
				"platform":         brand.Platform,
			}
			if brand.Commit != "" {
				info["commit"] = brand.Commit
			}
			if asJSON {
				return printJSON(info)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "portal %s (parity %s, api rev %d, %s)\n",
				brand.PortalVersion, brand.RexVersion, brand.APIRevision, brand.Platform)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

func newCompletionCmd(root *cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:       "completion [bash|fish|nu|powershell|zsh]",
		Short:     "Generate shell completion",
		ValidArgs: []string{"bash", "fish", "nu", "powershell", "zsh"},
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "bash",
			Short: "Generate the autocompletion script for bash",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return root.GenBashCompletion(c.OutOrStdout())
			},
		},
		&cobra.Command{
			Use:   "fish",
			Short: "Generate the autocompletion script for fish",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return root.GenFishCompletion(c.OutOrStdout(), true)
			},
		},
		&cobra.Command{
			Use:   "powershell",
			Short: "Generate the autocompletion script for powershell",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return root.GenPowerShellCompletionWithDesc(c.OutOrStdout())
			},
		},
		&cobra.Command{
			Use:   "zsh",
			Short: "Generate the autocompletion script for zsh",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return root.GenZshCompletion(c.OutOrStdout())
			},
		},
	)
	return cmd
}
