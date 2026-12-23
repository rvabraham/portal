package cli

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/audio"
	"github.com/rvabraham/portal/internal/auth"
	"github.com/rvabraham/portal/internal/blockplugin"
	"github.com/rvabraham/portal/internal/clipboard"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/onboarding"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tailscale"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
	"github.com/rvabraham/portal/internal/tunnel"
	"github.com/rvabraham/portal/internal/viewer"
)

func newServerCmd(gf *GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Manage the Portal server",
	}
	cmd.AddCommand(
		newServerRunCmd(gf, "run"),
		newServerRunCmd(gf, "serve"),
		newServerStatusCmd(gf),
		newServerStopCmd(gf),
		newM4ServerPairingCmd(gf),
	)
	return cmd
}

func newServerRunCmd(gf *GlobalFlags, name string) *cobra.Command {
	var socketPath string
	var stateDir string
	var exitEmpty bool
	var autostarted bool
	var doRestore bool
	var builtinsEnabled bool
	var policyFile string
	var relayURL string
	var listenTLS string
	var tlsCert string
	var tlsKey string
	var listenAddr string
	var extraListen []string
	var configPath string
	var noFS bool
	var allowAnonymous bool
	var logFormat string
	var logLevel string
	var logMaxSize string
	var socketMode string
	var maxBlocks, maxPanes, maxSessions, maxWindows int
	var tailnetAllowIdentified bool
	var tailscaleMode, tailscaleAdvTag, tailscaleAuthKeyFile, tailscaleControlURL, tailscaleHostname, tailscaledSocket string
	var tailscaleAllowMembers bool
	var wsOriginPatterns []string
	cmd := &cobra.Command{
		Use:   name,
		Short: "Run the Portal server in the foreground",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := ghostty.Check(); err != nil {
				return err
			}
			if socketPath == "" && listenAddr != "" {
				scheme, addr := transport.ParseEndpoint(listenAddr)
				if scheme == "unix" || scheme == "" {
					socketPath = addr
				}
			}
			if socketPath == "" {
				_, addr := transport.ParseEndpoint(gf.endpoint())
				socketPath = addr
			}
			if stateDir == "" {
				stateDir = transport.StateDir()
			}
			_ = extraListen
			_ = allowAnonymous
			_ = logFormat
			_ = logLevel
			_ = logMaxSize
			_ = socketMode
			_ = tailnetAllowIdentified
			_ = tailscaleMode
			_ = tailscaleAdvTag
			_ = tailscaleAuthKeyFile
			_ = tailscaleControlURL
			_ = tailscaleHostname
			_ = tailscaledSocket
			_ = tailscaleAllowMembers
			_ = wsOriginPatterns
			endpoint := "unix://" + socketPath
			eng := restore.NewEngine(builtinsEnabled)
			reg := server.NewRegistry()
			tc := terminal.NewCreator()
			tc.StateDir = stateDir
			tc.Engine = eng
			reg.Add(tc)
			if !noFS {
				reg.Add(fs.NewCreator())
			}
			reg.Add(onboarding.NewCreator())
			reg.Add(tunnel.NewCreator())
			reg.Add(audio.NewCreator())
			reg.Add(viewer.NewCreator())

			srv := server.New(server.Config{
				Endpoint:    endpoint,
				Addresses:   []string{socketPath},
				Transport:   "unix",
				Admission:   "peer_credentials",
				StateDir:    stateDir,
				ExitEmpty:   exitEmpty,
				Autostarted: autostarted,
				MaxSessions:       maxSessions,
				MaxBlocks:         maxBlocks,
				MaxPanesPerWindow: maxPanes,
				MaxWindowsPerSess: maxWindows,
				OnStop: func(s *server.Server) {
					if doRestore {
						_ = restore.SaveSnapshot(stateDir, endpoint, s.ExportSnapshot())
					}
				},
			}, reg)
			hub := server.NewDataHub(srv)
			router := api.NewRouter(hub)
			pol, _ := auth.LoadPolicyFile(policyFile)
			enforcer := auth.NewEnforcer(pol)
			srv.SetMethodPolicy(func(pr protocol.Principal, method string) (bool, string) {
				dec := enforcer.AllowMethod(pr, method, auth.IsNetworkPrincipal(pr))
				return dec.Allowed, dec.Reason
			})
			pairID, _ := pairing.LoadOrCreateIdentity(filepath.Join(stateDir, "pairing-identity.json"))
			pairLn := pairing.NewConnListener("pairing")
			pairMgr := pairing.NewManager(pairID, relayURL, func(conn net.Conn, dev pairing.PairedDevice) {
				pairLn.Push(conn)
			})
			defer pairMgr.Shutdown()
			defer pairLn.Close()
			pairListener := transport.NewListener(pairLn, "paired://local", true, srv, hub)
			pairListener.SetPolicy(enforcer)
			go func() { _ = pairListener.Serve() }()
			tsMgr := tailscale.NewManager(nil, nil)
			defer tsMgr.Close()
			router.SetPairingManager(pairMgr)
			router.SetTailscaleManager(tsMgr)
			router.SetClipboardStore(clipboard.NewStore(0, 0))
			srv.SetNetworkStatusProviders(
				func() any { return pairMgr.Status() },
				func() any { return tsMgr.Status() },
			)
			plugMgr := blockplugin.NewManager(srv, func(level, plugin, msg string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "[plugin:%s:%s] %s\n", level, plugin, msg)
			})
			defer plugMgr.Close()
			luaHost := api.NewServerLuaHost(srv, router, func(level, source, msg string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "[lua:%s] %s: %s\n", level, source, msg)
			})
			cfgMgr := lua.NewConfigManager(configPath, srv.InstanceID(), luaHost)
			defer cfgMgr.Close()
			router.SetConfigManager(cfgMgr)
			router.SetPluginManager(plugMgr)
			srv.SetStatusProviders(func() server.StatusConfig {
				gen, hash := cfgMgr.Status()
				return server.StatusConfig{Generation: gen, Hash: hash}
			}, plugMgr.Statuses)
			_, _, _, _ = cfgMgr.Reload()
			plugMgr.Sync(cfgMgr.ActivePlugins())
			router.SyncCreatorActions(srv)
			srv.SetRouter(router)

			if doRestore {
				if snap, ok, err := restore.LoadSnapshot(stateDir, endpoint); err == nil && ok {
					_ = srv.ImportSnapshot(snap)
				}
			}

			ln, err := transport.ListenUnix(socketPath, srv, hub)
			if err != nil {
				return err
			}
			ln.SetPolicy(enforcer)
			if listenTLS != "" {
				var tcfg *tls.Config
				if tlsCert != "" && tlsKey != "" {
					tcfg, err = transport.LoadServerTLSConfig(tlsCert, tlsKey, tls.RequestClientCert, nil)
				} else {
					cert, _, gerr := transport.GenerateSelfSignedCert("127.0.0.1", "localhost")
					err = gerr
					if err == nil {
						tcfg = transport.NewServerTLSConfig([]tls.Certificate{cert}, tls.RequestClientCert, nil)
					}
				}
				if err != nil {
					return err
				}
				tln, terr := transport.ListenTLS(listenTLS, tcfg, srv, hub)
				if terr != nil {
					return terr
				}
				tln.SetPolicy(enforcer)
				go func() { _ = tln.Serve() }()
			}
			if gf.Verbose > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "portal server listening on %s (libghostty-vt %s)\n", ln.Endpoint(), ghostty.Version())
			}

			sigCh := make(chan os.Signal, 2)
			signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
			defer signal.Stop(sigCh)
			go func() {
				<-sigCh
				srv.Stop()
			}()

			return ln.Serve()
		},
	}
	cmd.Flags().StringVar(&socketPath, "socket", "", "Unix socket path")
	cmd.Flags().StringVar(&stateDir, "state-dir", "", "persistent state directory")
	cmd.Flags().BoolVar(&exitEmpty, "exit-empty", false, "stop after last session and connection close")
	cmd.Flags().BoolVar(&autostarted, "autostarted", false, "mark server as started by a portal command")
	cmd.Flags().BoolVar(&doRestore, "restore", true, "save state on stop and restore on start")
	cmd.Flags().BoolVar(&builtinsEnabled, "resume-trust-builtins", true, "enable built-in resume trust rules")
	cmd.Flags().StringVar(&policyFile, "policy", "", "path to device policy JSON file")
	cmd.Flags().StringVar(&relayURL, "relay-url", os.Getenv("PORTAL_RELAY_URL"), "open self-hosted pairing relay URL")
	cmd.Flags().StringVar(&listenTLS, "listen-tls", "", "additional TLS 1.3 (X25519MLKEM768) listen address")
	cmd.Flags().StringVar(&tlsCert, "tls-cert", "", "TLS server certificate PEM path")
	cmd.Flags().StringVar(&tlsKey, "tls-key", "", "TLS server key PEM path")
	cmd.Flags().StringVar(&configPath, "config", "", "path to Lua config file (init.lua)")
	cmd.Flags().StringVar(&listenAddr, "listen", "", "primary listen endpoint (e.g. unix:///path/to.sock)")
	cmd.Flags().StringArrayVar(&extraListen, "extra-listen", nil, "additional listen endpoint (repeatable)")
	cmd.Flags().BoolVar(&noFS, "no-fs", false, "disable the com.superlogical.fs block creator")
	cmd.Flags().BoolVar(&allowAnonymous, "allow-anonymous", false, "allow anonymous network clients")
	cmd.Flags().StringVar(&logFormat, "log-format", "text", "log format (text or json)")
	cmd.Flags().StringVar(&logLevel, "log-level", "info", "log level (debug, info, warn, error)")
	cmd.Flags().StringVar(&logMaxSize, "log-max-size", "", "maximum log file size before rotation")
	cmd.Flags().StringVar(&socketMode, "socket-mode", "", "file mode for Unix domain sockets")
	cmd.Flags().IntVar(&maxBlocks, "max-blocks", 0, "maximum blocks per server")
	cmd.Flags().IntVar(&maxPanes, "max-panes", 0, "maximum panes per window")
	cmd.Flags().IntVar(&maxSessions, "max-sessions", 0, "maximum sessions per server")
	cmd.Flags().IntVar(&maxWindows, "max-windows", 0, "maximum windows per session")
	cmd.Flags().BoolVar(&tailnetAllowIdentified, "tailnet-allow-identified", false, "allow identified tailnet callers")
	cmd.Flags().StringVar(&tailscaleMode, "tailscale", "", "Tailscale mode")
	cmd.Flags().StringVar(&tailscaleAdvTag, "tailscale-advertise-tag", "", "Tailscale ACL tag to advertise")
	cmd.Flags().BoolVar(&tailscaleAllowMembers, "tailscale-allow-tailnet-members", false, "allow any tailnet member")
	cmd.Flags().StringVar(&tailscaleAuthKeyFile, "tailscale-auth-key-file", "", "path to Tailscale auth key file")
	cmd.Flags().StringVar(&tailscaleControlURL, "tailscale-control-url", "", "custom Tailscale control URL")
	cmd.Flags().StringVar(&tailscaleHostname, "tailscale-hostname", "", "Tailscale device hostname")
	cmd.Flags().StringVar(&tailscaledSocket, "tailscaled-socket", "", "path to tailscaled socket")
	cmd.Flags().StringArrayVar(&wsOriginPatterns, "websocket-origin-pattern", nil, "allowed WebSocket origin pattern (repeatable)")
	return cmd
}

func newServerStatusCmd(gf *GlobalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show server status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			origAuto := gf.Autostart
			gf.Autostart = false
			defer func() { gf.Autostart = origAuto }()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			var status map[string]any
			if err := c.Call(ctx, "server.status", nil, &status); err != nil {
				return err
			}
			if asJSON {
				ep := gf.endpoint()
				var who map[string]any
				_ = c.Call(ctx, "server.whoami", nil, &who)
				var ver map[string]any
				_ = c.Call(ctx, "server.version", nil, &ver)
				out := map[string]any{
					"api_revision":  status["api_revision"],
					"device_policy": defaultDevicePolicyMap(),
					"endpoint":      ep,
					"exit_empty":    status["exit_empty"],
					"host_id":       status["host_id"],
					"instance_id":   status["instance_id"],
					"listeners":     status["listeners"],
					"log_path":      filepath.Join(transport.StateDir(), "server.log"),
					"pairing":       status["pairing"],
					"pid":           status["pid"],
					"rex_version":   status["rex_version"],
					"session_count": status["session_count"],
					"started_at":    status["started_at"],
					"tailscale":     status["tailscale"],
					"you":           map[string]any{},
				}
				if out["pairing"] == nil {
					out["pairing"] = map[string]any{"state": "off"}
				}
				if out["tailscale"] == nil {
					out["tailscale"] = map[string]any{"state": "disabled", "allow_tailnet_members": false}
				}
				if out["rex_version"] == nil && ver != nil {
					out["rex_version"] = ver["rex_version"]
				}
				if out["listeners"] != nil {
					if ls, ok := out["listeners"].([]any); ok && len(ls) > 0 {
						if l0, ok := ls[0].(map[string]any); ok {
							if lep, ok := l0["endpoint"].(string); ok && lep != "" {
								out["endpoint"] = lep
							}
						}
					}
				}
				if who != nil {
					if pr, ok := who["principal"].(map[string]any); ok {
						out["you"] = pr
					}
				}
				return printJSON(out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pid: %v\ninstance_id: %v\nsessions: %v\napi_revision: %v\n",
				status["pid"], status["instance_id"], status["session_count"], status["api_revision"])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output status as JSON")
	return cmd
}

func defaultDevicePolicyMap() map[string]any {
	p, _ := auth.LoadPolicyFile("")
	return map[string]any{
		"managed":           p.Enabled,
		"remote_access":     map[string]any{"allowed": p.AllowNetwork},
		"tailscale":         map[string]any{"allowed": p.AllowTailnet},
		"anonymous":         map[string]any{"allowed": p.AllowAnonymous},
		"pairing":           map[string]any{"allowed": p.AllowPairing},
		"network_plugins":   map[string]any{"allowed": true},
		"websocket_origins": map[string]any{"any": true},
	}
}

func newServerStopCmd(gf *GlobalFlags) *cobra.Command {
	var discard bool
	var ifIdle bool
	var stateDir string
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the running server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), gf.Timeout)
			defer cancel()
			origAuto := gf.Autostart
			gf.Autostart = false
			defer func() { gf.Autostart = origAuto }()
			c, err := gf.dial(ctx)
			if err != nil {
				return err
			}
			defer c.Close()
			if ifIdle {
				var st struct {
					SessionCount int `json:"session_count"`
				}
				if err := c.Call(ctx, "server.status", nil, &st); err == nil && st.SessionCount > 0 {
					return nil
				}
			}
			if err := c.Call(ctx, "server.stop", nil, &map[string]any{}); err != nil {
				return err
			}
			if discard {
				dir := stateDir
				if dir == "" {
					dir = transport.StateDir()
				}
				_ = os.Remove(filepath.Join(dir, "snapshot.json"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&discard, "discard", false, "delete the saved sessions once the server has stopped")
	cmd.Flags().BoolVar(&ifIdle, "if-idle", false, "stop only if the server has no sessions and no other connected clients")
	cmd.Flags().StringVar(&stateDir, "state-dir", "", "find the saved sessions for --discard below DIR")
	return cmd
}
