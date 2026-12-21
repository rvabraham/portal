package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/audio"
	"github.com/rvabraham/portal/internal/blockplugin"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/onboarding"
	"github.com/rvabraham/portal/internal/restore"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
	"github.com/rvabraham/portal/internal/tunnel"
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
	cmd := &cobra.Command{
		Use:   name,
		Short: "Run the Portal server in the foreground",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := ghostty.Check(); err != nil {
				return err
			}
			if socketPath == "" {
				_, addr := transport.ParseEndpoint(gf.endpoint())
				socketPath = addr
			}
			if stateDir == "" {
				stateDir = transport.StateDir()
			}
			endpoint := "unix://" + socketPath
			eng := restore.NewEngine(builtinsEnabled)
			reg := server.NewRegistry()
			tc := terminal.NewCreator()
			tc.StateDir = stateDir
			tc.Engine = eng
			reg.Add(tc)
			reg.Add(fs.NewCreator())
			reg.Add(onboarding.NewCreator())
			reg.Add(tunnel.NewCreator())
			reg.Add(audio.NewCreator())

			srv := server.New(server.Config{
				Endpoint:    endpoint,
				Addresses:   []string{socketPath},
				Transport:   "unix",
				Admission:   "peer_credentials",
				StateDir:    stateDir,
				ExitEmpty:   exitEmpty,
				Autostarted: autostarted,
				OnStop: func(s *server.Server) {
					if doRestore {
						_ = restore.SaveSnapshot(stateDir, endpoint, s.ExportSnapshot())
					}
				},
			}, reg)
			hub := server.NewDataHub(srv)
			router := api.NewRouter(hub)
			plugMgr := blockplugin.NewManager(srv, func(level, plugin, msg string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "[plugin:%s:%s] %s\n", level, plugin, msg)
			})
			defer plugMgr.Close()
			luaHost := api.NewServerLuaHost(srv, router, func(level, source, msg string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "[lua:%s] %s: %s\n", level, source, msg)
			})
			cfgMgr := lua.NewConfigManager("", srv.InstanceID(), luaHost)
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
				return printJSON(status)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pid: %v\ninstance_id: %v\nsessions: %v\napi_revision: %v\n",
				status["pid"], status["instance_id"], status["session_count"], status["api_revision"])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output status as JSON")
	return cmd
}

func newServerStopCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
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
			return c.Call(ctx, "server.stop", nil, &map[string]any{})
		},
	}
}
