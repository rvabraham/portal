// Package cli implements Portal's command-line interface.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/transport"
)

// GlobalFlags are shared across all CLI subcommands.
type GlobalFlags struct {
	Server    string
	Host      string
	Client    string
	Autostart bool
	Timeout   time.Duration
	Color     string
	Verbose   int
}

// NewRootCommand builds the portal cobra command tree.
func NewRootCommand() *cobra.Command {
	gf := &GlobalFlags{
		Autostart: os.Getenv(brand.EnvAutostart) != "0",
		Timeout:   10 * time.Second,
		Color:     "auto",
	}

	root := &cobra.Command{
		Use:           brand.Binary,
		Short:         "The multiplexer for all work.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.StringVarP(&gf.Server, "server", "S", "", "connect to SERVER address or socket path")
	pf.StringVarP(&gf.Host, "host", "H", "", "connect to HOST (alias from hosts.json or ssh:// URL)")
	pf.StringVarP(&gf.Client, "client", "C", "", "act on client CLIENT, given as a label or ID")
	pf.BoolVar(&gf.Autostart, "autostart", gf.Autostart, "start a missing local server")
	pf.DurationVar(&gf.Timeout, "timeout", gf.Timeout, "limit each connection and nonstreaming request to DURATION")
	pf.StringVar(&gf.Color, "color", gf.Color, "set color WHEN to auto, always, or never")
	pf.CountVarP(&gf.Verbose, "verbose", "v", "increase diagnostic verbosity")

	root.AddCommand(
		newServerCmd(gf),
		newNewCmd(gf),
		newLsCmd(gf),
		newRunCmd(gf),
		newSplitCmd(gf),
		newSendCmd(gf),
		newSendKeyCmd(gf),
		newCaptureCmd(gf),
		newKillCmd(gf),
		newFocusCmd(gf),
		newZoomCmd(gf),
		newWaitCmd(gf),
		newEventsCmd(gf),
		newAttachCmd(gf),
		newSessionCmd(gf),
		newWindowCmd(gf),
		newBlockCmd(gf),
		newClientCmd(gf),
		newAPICmd(gf),
		newWhoamiCmd(gf),
		newVersionCmd(gf),
		newCompletionCmd(root),
	)
	addM2Commands(root, gf)
	return root
}

func (g *GlobalFlags) endpoint() string {
	if g.Server != "" {
		return transport.ResolveHostAlias(g.Server, "")
	}
	if g.Host != "" {
		return transport.ResolveHostAlias(g.Host, "")
	}
	if v := strings.TrimSpace(os.Getenv(brand.EnvServer)); v != "" {
		return v
	}
	return "unix://" + transport.DefaultSocketPath()
}

func (g *GlobalFlags) dial(ctx context.Context, features ...string) (*client.Client, error) {
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ep := g.endpoint()
	opts := client.DialOptions{
		Endpoint: ep,
		ClientHello: protocol.ClientHello{
			Kind:    "cli",
			Name:    brand.Binary,
			Version: brand.PortalVersion,
		},
		Features: features,
		Timeout:  timeout,
	}
	c, err := client.Dial(ctx, opts)
	if err == nil {
		return c, nil
	}
	// Only autostart for the default local Unix socket when enabled.
	if !g.Autostart || g.Server != "" || (g.Host != "" && !strings.EqualFold(g.Host, "local")) {
		return nil, err
	}
	scheme, sockPath := transport.ParseEndpoint(ep)
	if scheme != "unix" {
		return nil, err
	}
	if serr := autostartServer(sockPath); serr != nil {
		return nil, fmt.Errorf("connect to %s: %w (autostart failed: %v)", ep, err, serr)
	}
	deadline := time.Now().Add(g.Timeout)
	for time.Now().Before(deadline) {
		c, derr := client.Dial(ctx, opts)
		if derr == nil {
			return c, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for autostarted server at %s", sockPath)
}

func autostartServer(sockPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return err
	}
	cmd := exec.Command(exe, "server", "run", "--socket", sockPath, "--autostarted")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Start()
}

func resolveSessionID(ctx context.Context, c *client.Client, ref string) (string, error) {
	if ref == "" {
		ref = strings.TrimSpace(os.Getenv(brand.EnvSession))
	}
	if ref == "" {
		var list struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
				Label     string `json:"label"`
			} `json:"sessions"`
		}
		if err := c.Call(ctx, "session.list", nil, &list); err != nil {
			return "", err
		}
		if len(list.Sessions) == 0 {
			return "", fmt.Errorf("no sessions exist")
		}
		return list.Sessions[0].SessionID, nil
	}
	var out struct {
		Results []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
			Target *struct {
				SessionID string `json:"session_id"`
			} `json:"target"`
		} `json:"results"`
	}
	if err := c.Call(ctx, "target.resolve", map[string]any{"kinds": []string{"session"}, "queries": []string{ref}}, &out); err != nil {
		return "", err
	}
	if len(out.Results) == 0 || out.Results[0].Status != "resolved" || out.Results[0].Target == nil {
		reason := fmt.Sprintf("session %q not found", ref)
		if len(out.Results) > 0 && out.Results[0].Reason != "" {
			reason = out.Results[0].Reason
		}
		return "", fmt.Errorf("%s", reason)
	}
	return out.Results[0].Target.SessionID, nil
}

func resolveBlock(ctx context.Context, c *client.Client, sessRef, blockRef string) (string, string, error) {
	if blockRef != "" {
		var out struct {
			Results []struct {
				Status string `json:"status"`
				Target *struct {
					SessionID string `json:"session_id"`
					BlockID   string `json:"block_id"`
				} `json:"target"`
			} `json:"results"`
		}
		scope := map[string]any{}
		if sessRef != "" {
			scope["session"] = sessRef
		}
		req := map[string]any{"kinds": []string{"block"}, "queries": []string{blockRef}}
		if len(scope) > 0 {
			req["scope"] = scope
		}
		if err := c.Call(ctx, "target.resolve", req, &out); err == nil && len(out.Results) > 0 && out.Results[0].Status == "resolved" && out.Results[0].Target != nil && out.Results[0].Target.BlockID != "" {
			t := out.Results[0].Target
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": t.SessionID}, &map[string]any{}); err != nil {
				return "", "", err
			}
			return t.SessionID, t.BlockID, nil
		}
	}
	if blockRef == "" {
		if envBlock := strings.TrimSpace(os.Getenv(brand.EnvBlock)); envBlock != "" {
			var out struct {
				Results []struct {
					Status string `json:"status"`
					Target *struct {
						SessionID string `json:"session_id"`
						BlockID   string `json:"block_id"`
					} `json:"target"`
				} `json:"results"`
			}
			if err := c.Call(ctx, "target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{envBlock}}, &out); err == nil && len(out.Results) > 0 && out.Results[0].Status == "resolved" && out.Results[0].Target != nil && out.Results[0].Target.BlockID != "" {
				t := out.Results[0].Target
				if err := c.Call(ctx, "session.attach", map[string]any{"session_id": t.SessionID}, &map[string]any{}); err != nil {
					return "", "", err
				}
				return t.SessionID, t.BlockID, nil
			}
		}
	}
	sid, err := resolveSessionID(ctx, c, sessRef)
	if err != nil {
		return "", "", err
	}
	var view struct {
		View struct {
			ActiveWindowID *string `json:"active_window_id"`
			Windows        []struct {
				WindowID       string  `json:"window_id"`
				FocusedBlockID *string `json:"focused_block_id"`
			} `json:"windows"`
		} `json:"view"`
	}
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &view); err != nil {
		return "", "", err
	}
	if blockRef != "" {
		return "", "", fmt.Errorf("block %q not found", blockRef)
	}
	for _, w := range view.View.Windows {
		if view.View.ActiveWindowID != nil && w.WindowID == *view.View.ActiveWindowID && w.FocusedBlockID != nil {
			return sid, *w.FocusedBlockID, nil
		}
	}
	for _, w := range view.View.Windows {
		if w.FocusedBlockID != nil {
			return sid, *w.FocusedBlockID, nil
		}
	}
	return "", "", fmt.Errorf("session %s has no focused block", sid)
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(b))
	return err
}
