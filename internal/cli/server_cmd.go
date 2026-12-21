package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/api"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/transport"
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
			reg := server.NewRegistry()
			reg.Add(terminal.NewCreator())

			srv := server.New(server.Config{
				Endpoint:    "unix://" + socketPath,
				Addresses:   []string{socketPath},
				Transport:   "unix",
				Admission:   "peer_credentials",
				StateDir:    stateDir,
				ExitEmpty:   exitEmpty,
				Autostarted: autostarted,
			}, reg)
			hub := server.NewDataHub(srv)
			srv.SetRouter(api.NewRouter(hub))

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
