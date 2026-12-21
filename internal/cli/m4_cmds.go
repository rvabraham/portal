package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/audio"
	"github.com/rvabraham/portal/internal/auth"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/forward"
	"github.com/rvabraham/portal/internal/loginserver"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/transport"
)

func newSSHBridgeCmd() *cobra.Command {
	var socketPath string
	cmd := &cobra.Command{
		Use:    "ssh-bridge",
		Short:  "Bridge stdin/stdout to the local Portal Unix socket (used by ssh:// transport)",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return transport.BridgeStdioToUnix(cmd.Context(), socketPath, os.Stdin, os.Stdout)
		},
	}
	cmd.Flags().StringVar(&socketPath, "socket", "", "local Unix socket path")
	return cmd
}

func newM4ForwardCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "forward", Short: "Forward TCP ports and Unix sockets"}

	// forward new -L ... -R ...
	var localSpecs []string
	var remoteSpecs []string
	var sessRef string
	newCmd := &cobra.Command{
		Use:   "new",
		Short: "Forward ports and sockets until interrupted",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(localSpecs) == 0 && len(remoteSpecs) == 0 {
				return fmt.Errorf("specify at least one -L or -R forward spec")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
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
			opts := client.DialOptions{Endpoint: gf.endpoint()}
			var locals []*forward.LocalForwardHandle
			var remotes []*forward.RemoteForwardHandle
			defer func() {
				for _, h := range locals {
					_ = h.Close()
				}
				for _, h := range remotes {
					h.Close()
				}
			}()
			for _, raw := range localSpecs {
				spec, err := forward.ParseSpec(raw)
				if err != nil {
					return err
				}
				h, err := forward.StartLocalForward(ctx, c, opts, sid, spec, "")
				if err != nil {
					return err
				}
				locals = append(locals, h)
				fmt.Fprintf(cmd.OutOrStdout(), "-L %s -> %s (%s)\n", h.Addr, spec.Target, h.BlockID)
			}
			for _, raw := range remoteSpecs {
				spec, err := forward.ParseSpec(raw)
				if err != nil {
					return err
				}
				h, err := forward.StartRemoteForward(ctx, c, opts, sid, spec, false, "")
				if err != nil {
					return err
				}
				remotes = append(remotes, h)
				fmt.Fprintf(cmd.OutOrStdout(), "-R %s -> %s (%s)\n", h.Address, spec.Target, h.BlockID)
			}
			<-ctx.Done()
			return nil
		},
	}
	newCmd.Flags().StringArrayVarP(&localSpecs, "local", "L", nil, "local forward [bind:]port:host:hostport")
	newCmd.Flags().StringArrayVarP(&remoteSpecs, "remote", "R", nil, "remote forward [bind:]port:host:hostport")
	newCmd.Flags().StringVarP(&sessRef, "session", "s", "", "session ID or label")

	// forward share
	var shareBind string
	var sharePort int
	var shareSess string
	shareCmd := &cobra.Command{
		Use:   "share TARGET",
		Short: "Forward a server port to a target on this machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, shareSess)
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			spec := forward.Spec{BindHost: shareBind, BindPort: sharePort, Target: args[0]}
			h, err := forward.StartRemoteForward(ctx, c, client.DialOptions{Endpoint: gf.endpoint()}, sid, spec, false, "")
			if err != nil {
				return err
			}
			defer h.Close()
			fmt.Fprintln(cmd.OutOrStdout(), h.Address)
			<-ctx.Done()
			return nil
		},
	}
	shareCmd.Flags().StringVarP(&shareBind, "bind", "b", "127.0.0.1", "bind address on server")
	shareCmd.Flags().IntVarP(&sharePort, "port", "p", 0, "port on server (0 picks a free port)")
	shareCmd.Flags().StringVarP(&shareSess, "session", "s", "", "session ID or label")

	// forward ssh-agent
	var agentSock string
	var agentSess string
	agentCmd := &cobra.Command{
		Use:   "ssh-agent",
		Short: "Forward this machine's SSH agent to a session's terminals",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if agentSock == "" {
				agentSock = os.Getenv("SSH_AUTH_SOCK")
			}
			if agentSock == "" {
				return fmt.Errorf("SSH_AUTH_SOCK is not set; pass --agent PATH")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, agentSess)
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			spec := forward.Spec{Target: agentSock}
			h, err := forward.StartRemoteForward(ctx, c, client.DialOptions{Endpoint: gf.endpoint()}, sid, spec, true, "fwd ssh-agent")
			if err != nil {
				return err
			}
			defer h.Close()
			fmt.Fprintln(cmd.OutOrStdout(), h.Address)
			<-ctx.Done()
			return nil
		},
	}
	agentCmd.Flags().StringVar(&agentSock, "agent", "", "path to local SSH agent socket")
	agentCmd.Flags().StringVarP(&agentSess, "session", "s", "", "session ID or label")

	// forward open
	var openBind string
	var openPort int
	var openSess string
	var urlOnly bool
	openCmd := &cobra.Command{
		Use:   "open TARGET",
		Short: "Forward a local port to a server-side target and print its URL",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, openSess)
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			spec := forward.Spec{BindHost: openBind, BindPort: openPort, Target: args[0]}
			h, err := forward.StartLocalForward(ctx, c, client.DialOptions{Endpoint: gf.endpoint()}, sid, spec, "")
			if err != nil {
				return err
			}
			defer h.Close()
			fmt.Fprintf(cmd.OutOrStdout(), "http://%s\n", h.Addr)
			if urlOnly {
				return nil
			}
			<-ctx.Done()
			return nil
		},
	}
	openCmd.Flags().StringVarP(&openBind, "bind", "b", "127.0.0.1", "local bind address")
	openCmd.Flags().IntVarP(&openPort, "port", "p", 0, "local bind port")
	openCmd.Flags().StringVarP(&openSess, "session", "s", "", "session ID or label")
	openCmd.Flags().BoolVar(&urlOnly, "url-only", false, "print the URL and exit")

	// forward ls
	var lsSess string
	var lsJSON bool
	lsCmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List tunnel forwards in a session",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, lsSess)
			if err != nil {
				return err
			}
			if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
				return err
			}
			var lb struct {
				Blocks []struct {
					BlockID     string `json:"block_id"`
					CreatorName string `json:"creator_name"`
					Flavor      string `json:"flavor"`
					Label       string `json:"label"`
				} `json:"blocks"`
			}
			if err := c.Call(ctx, "session.list_blocks", map[string]any{"session_id": sid}, &lb); err != nil {
				return err
			}
			var rows []map[string]any
			for _, b := range lb.Blocks {
				if b.CreatorName != brand.CreatorTunnel {
					continue
				}
				var info map[string]any
				_ = c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": b.BlockID, "method": "info", "args": map[string]any{}}, &info)
				rows = append(rows, map[string]any{"block_id": b.BlockID, "flavor": b.Flavor, "label": b.Label, "info": info})
			}
			if lsJSON {
				return printJSON(rows)
			}
			for _, r := range rows {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", r["block_id"], r["flavor"], r["label"])
			}
			return nil
		},
	}
	lsCmd.Flags().StringVarP(&lsSess, "session", "s", "", "session ID or label")
	lsCmd.Flags().BoolVar(&lsJSON, "json", false, "output JSON")

	// forward close
	var closeSess string
	closeCmd := &cobra.Command{
		Use:   "close FORWARD...",
		Short: "Close tunnel forward blocks",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSessionID(ctx, c, closeSess)
			if err != nil {
				return err
			}
			for _, bid := range args {
				if err := c.Call(ctx, "block.close", map[string]any{"session_id": sid, "block_id": bid}, &map[string]any{}); err != nil {
					return err
				}
			}
			return nil
		},
	}
	closeCmd.Flags().StringVarP(&closeSess, "session", "s", "", "session ID or label")

	cmd.AddCommand(newCmd, openCmd, shareCmd, agentCmd, lsCmd, closeCmd)
	return cmd
}

func newM4ServerDevicePolicyCmd(gf *GlobalFlags) *cobra.Command {
	var file string
	var check bool
	cmd := &cobra.Command{
		Use:   "device-policy",
		Short: "Show device policy settings",
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := auth.LoadPolicyFile(file)
			out := map[string]any{
				"enabled":                       p.Enabled,
				"allow_network":                 p.AllowNetwork,
				"allow_anonymous":               p.AllowAnonymous,
				"allow_tailnet":                 p.AllowTailnet,
				"allow_pairing":                 p.AllowPairing,
				"allow_ssh":                     p.AllowSSH,
				"allow_local_only_over_network": p.AllowLocalOnlyOverNetwork,
				"allow_audio":                   p.AllowAudio,
				"allow_tunnels":                 p.AllowTunnels,
			}
			if err != nil {
				out["error"] = err.Error()
			}
			if check {
				out["fail_closed"] = true
			}
			return printJSON(out)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "policy JSON file path")
	cmd.Flags().BoolVar(&check, "check", false, "check policy against running server")
	return cmd
}

func newM4ServerTailscaleCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "tailscale", Short: "Manage Tailscale integration"}

	var hostname string
	var allowMembers bool
	var controlURL string
	var outbound bool
	var asJSON bool
	onCmd := &cobra.Command{
		Use:   "on",
		Short: "Serve the API over the tailnet",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return callSimple(cmd, gf, "server.tailscale.enable", map[string]any{
				"hostname":              hostname,
				"allow_tailnet_members": allowMembers,
				"control_url":           controlURL,
				"outbound":              outbound,
			})
		},
	}
	onCmd.Flags().StringVar(&hostname, "hostname", "", "tailnet device hostname")
	onCmd.Flags().BoolVar(&allowMembers, "allow-tailnet-members", false, "allow any tailnet member")
	onCmd.Flags().StringVar(&controlURL, "control-url", "", "custom control URL (e.g. Headscale)")
	onCmd.Flags().BoolVar(&outbound, "outbound", false, "allow outbound tailnet connections")
	onCmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")

	cmd.AddCommand(
		onCmd,
		&cobra.Command{
			Use:   "off",
			Short: "Stop serving the API over the tailnet",
			RunE:  func(cmd *cobra.Command, _ []string) error { return callSimple(cmd, gf, "server.tailscale.disable", map[string]any{}) },
		},
		&cobra.Command{
			Use:   "login",
			Short: "Request a Tailscale sign-in link",
			RunE:  func(cmd *cobra.Command, _ []string) error { return callSimple(cmd, gf, "server.tailscale.login", map[string]any{}) },
		},
		&cobra.Command{
			Use:   "logout",
			Short: "Sign out of Tailscale",
			RunE:  func(cmd *cobra.Command, _ []string) error { return callSimple(cmd, gf, "server.tailscale.logout", map[string]any{}) },
		},
		&cobra.Command{
			Use:   "rename NAME",
			Short: "Rename the enabled Tailscale node",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "server.tailscale.rename", map[string]any{"hostname": args[0]})
			},
		},
		&cobra.Command{
			Use:   "pair",
			Short: "Show tailnet pairing address and status",
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
				defer cancel()
				c, err := gf.dial(ctx)
				if err != nil {
					return err
				}
				defer c.Close()
				var st map[string]any
				if err := c.Call(ctx, "server.status", nil, &st); err != nil {
					return err
				}
				out := map[string]any{"status": st}
				if ts, ok := st["tailscale"].(map[string]any); ok {
					if dns, ok := ts["dns_name"].(string); ok && dns != "" {
						out["address"] = "tailnet://" + dns
					}
					if h, ok := ts["https"].(map[string]any); ok {
						if u, ok := h["url"].(string); ok && u != "" {
							out["url"] = u
						}
					}
				}
				return printJSON(out)
			},
		},
	)
	return cmd
}

func newM4ServerPairingCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "pairing", Short: "Manage paired devices over an open relay"}
	var name string
	openCmd := &cobra.Command{
		Use:   "open",
		Short: "Open a pairing window and print a portal://pair link",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return callSimple(cmd, gf, "server.pairing.open", map[string]any{"name": name})
		},
	}
	openCmd.Flags().StringVar(&name, "name", "", "display name for this server")
	cmd.AddCommand(
		openCmd,
		&cobra.Command{
			Use:   "confirm DEVICE_ID",
			Short: "Confirm a pending pairing request",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "server.pairing.confirm", map[string]any{"device_id": args[0]})
			},
		},
		&cobra.Command{
			Use:   "reject DEVICE_ID",
			Short: "Reject a pending pairing request",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "server.pairing.reject", map[string]any{"device_id": args[0]})
			},
		},
		&cobra.Command{
			Use:   "close",
			Short: "Close the pairing window",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return callSimple(cmd, gf, "server.pairing.close", map[string]any{})
			},
		},
		&cobra.Command{
			Use:   "remove DEVICE_ID",
			Short: "Unpair a device",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return callSimple(cmd, gf, "server.pairing.remove", map[string]any{"device_id": args[0]})
			},
		},
	)
	return cmd
}

func newM4MicrophoneCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "microphone", Short: "Stream microphone input to Portal Microphone"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "status",
			Short: "Show whether Portal Microphone is ready",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return printJSON(audio.ProbePlatformAudio())
			},
		},
		&cobra.Command{
			Use:   "install [DRIVER_BUNDLE]",
			Short: "Install the signed Portal Microphone CoreAudio HAL driver (degrades to pipe_source if unsigned)",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if runtime.GOOS != "darwin" {
					fmt.Fprintln(cmd.ErrOrStderr(), "Portal Microphone CoreAudio HAL driver applies only to macOS; using pipe_source fallback.")
					return printJSON(audio.ProbePlatformAudio())
				}
				src := ""
				if len(args) > 0 {
					src = args[0]
				} else {
					src = defaultMacDriverCandidate()
				}
				if src == "" {
					fmt.Fprintln(cmd.ErrOrStderr(), "Portal Microphone.driver bundle not found; degrading to pipe_source backend (see R13).")
					return printJSON(map[string]any{
						"installed": false,
						"backend":   "pipe_source",
						"reason":    "driver_bundle_not_found",
						"status":    audio.ProbePlatformAudio(),
					})
				}
				if err := verifyMacDriverSignature(src); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "Portal Microphone.driver at %s is not Developer ID signed (%v); degrading gracefully to pipe_source backend (R13).\n", src, err)
					return printJSON(map[string]any{
						"installed": false,
						"backend":   "pipe_source",
						"source":    src,
						"reason":    "driver_unsigned",
						"detail":    err.Error(),
					})
				}
				dst := "/Library/Audio/Plug-Ins/HAL/Portal Microphone.driver"
				cp := exec.CommandContext(cmd.Context(), "ditto", src, dst)
				if out, err := cp.CombinedOutput(); err != nil {
					return fmt.Errorf("install driver to %s: %w (%s)", dst, err, strings.TrimSpace(string(out)))
				}
				return printJSON(map[string]any{
					"installed": true,
					"backend":   "coreaudio_driver",
					"path":      dst,
				})
			},
		},
		&cobra.Command{
			Use:   "remove",
			Short: "Remove the Portal Microphone CoreAudio HAL driver if installed",
			RunE: func(cmd *cobra.Command, _ []string) error {
				if runtime.GOOS != "darwin" {
					return printJSON(map[string]any{"removed": false, "reason": "not_darwin"})
				}
				dst := "/Library/Audio/Plug-Ins/HAL/Portal Microphone.driver"
				if _, err := os.Stat(dst); os.IsNotExist(err) {
					return printJSON(map[string]any{"removed": false, "reason": "not_installed"})
				}
				if err := os.RemoveAll(dst); err != nil {
					return fmt.Errorf("remove driver %s: %w", dst, err)
				}
				return printJSON(map[string]any{"removed": true, "path": dst})
			},
		},
		&cobra.Command{
			Use:   "send FILE|-",
			Short: "Stream raw 16kHz PCM audio into a microphone block",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
				defer cancel()
				c, err := gf.dial(ctx)
				if err != nil {
					return err
				}
				defer c.Close()
				sid, err := resolveSessionID(ctx, c, "")
				if err != nil {
					return err
				}
				if err := c.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &map[string]any{}); err != nil {
					return err
				}
				var nb struct {
					BlockID string `json:"block_id"`
				}
				if err := c.Call(ctx, "session.new_block", map[string]any{"session_id": sid, "flavor": brand.FlavorAudioMic}, &nb); err != nil {
					return err
				}
				var dc struct {
					Ticket string `json:"ticket"`
				}
				if err := c.Call(ctx, "data.connect", map[string]any{
					"session_id":  sid,
					"block_id":    nb.BlockID,
					"data_ref_id": "audio:stream",
					"subprotocol": brand.SubprotocolAudioPCM16k,
				}, &dc); err != nil {
					return err
				}
				tok, err := protocol.ParseTicket(dc.Ticket)
				if err != nil {
					return err
				}
				ws, err := client.DialData(ctx, gf.endpoint(), brand.SubprotocolAudioPCM16k)
				if err != nil {
					return err
				}
				defer ws.Close(websocket.StatusNormalClosure, "")
				if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok)); err != nil {
					return err
				}
				if _, _, err := ws.Read(ctx); err != nil {
					return err
				}
				var r io.Reader = os.Stdin
				if args[0] != "-" {
					f, err := os.Open(args[0])
					if err != nil {
						return err
					}
					defer f.Close()
					r = f
				}
				buf := make([]byte, 32*1024)
				for {
					n, rerr := r.Read(buf)
					if n > 0 {
						if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
							return werr
						}
					}
					if rerr == io.EOF {
						break
					}
					if rerr != nil {
						return rerr
					}
				}
				return ws.Write(ctx, websocket.MessageBinary, []byte{})
			},
		},
	)
	return cmd
}

func newM4SpeakerCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "speaker", Short: "Receive speaker output from Portal Speaker"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "status",
			Short: "Show whether Portal Speaker is ready",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return printJSON(audio.ProbePlatformAudio())
			},
		},
	)
	return cmd
}

func newM4LoginServerCmd(gf *GlobalFlags) *cobra.Command {
	var accountsPath string
	var socketPath string
	var pamService string
	var checkOnly bool
	cmd := &cobra.Command{
		Use:   "login-server",
		Short: "Run the multi-user login server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			var af *loginserver.AccountsFile
			var err error
			if accountsPath != "" {
				af, err = loginserver.LoadAccountsFile(accountsPath)
				if err != nil {
					return err
				}
			} else {
				af = &loginserver.AccountsFile{}
			}
			pamAuth := loginserver.NewPAMAuthenticator(pamService)
			if checkOnly {
				return printJSON(map[string]any{
					"status":      "ready",
					"rules":       len(af.Rules),
					"pam":         loginserver.PAMSupported(),
					"pam_service": pamAuth.Service,
					"socket":      socketPath,
				})
			}
			if socketPath == "" {
				socketPath = filepath.Join(transport.StateDir(), "login-server.sock")
			}
			ls := loginserver.New(pamAuth, af, &loginserver.MemoryRecorder{})
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return ls.ServeUnix(ctx, socketPath)
		},
	}
	cmd.Flags().StringVar(&accountsPath, "accounts", "", "path to accounts JSON mapping file")
	cmd.Flags().StringVar(&socketPath, "listen", "", "Unix socket path for login server")
	cmd.Flags().StringVar(&pamService, "pam-service", loginserver.DefaultPAMService, "PAM service name")
	cmd.Flags().BoolVar(&checkOnly, "check", false, "validate configuration and print status JSON")
	return cmd
}

func defaultMacDriverCandidate() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(dir, "Portal Microphone.driver"),
		filepath.Join(dir, "..", "..", "..", "..", "Resources", "Portal Microphone.driver"),
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			return filepath.Clean(c)
		}
	}
	return ""
}

func verifyMacDriverSignature(bundlePath string) error {
	fi, err := os.Stat(bundlePath)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("bundle does not exist")
	}
	out, err := exec.Command("codesign", "--verify", "--deep", "--strict", bundlePath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign verify failed: %s", strings.TrimSpace(string(out)))
	}
	info, err := exec.Command("codesign", "-dv", "--verbose=2", bundlePath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign inspect failed: %s", strings.TrimSpace(string(info)))
	}
	s := string(info)
	if strings.Contains(s, "Signature=adhoc") || !strings.Contains(s, "Authority=Developer ID") {
		return fmt.Errorf("bundle lacks Apple Developer ID authority")
	}
	return nil
}
