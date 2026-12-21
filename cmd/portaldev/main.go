// portaldev is the developer attach and protocol inspection harness.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/rvabraham/portal/internal/cli"
)

func main() {
	gf := &cli.GlobalFlags{
		Autostart: true,
		Timeout:   10 * time.Second,
	}
	root := &cobra.Command{
		Use:           "portaldev",
		Short:         "Developer harness for Portal",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVarP(&gf.Server, "server", "S", "", "connect to SERVER address or socket path")
	root.PersistentFlags().BoolVar(&gf.Autostart, "autostart", true, "start a missing local server")

	var useGhostsnp bool
	attach := &cobra.Command{
		Use:   "attach [SESSION|BLOCK]",
		Short: "Attach interactively to a terminal block",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			if len(args) > 0 {
				ref = args[0]
			}
			return cli.RunAttach(cmd.Context(), gf, ref, useGhostsnp, os.Stdin, os.Stdout)
		},
	}
	attach.Flags().BoolVar(&useGhostsnp, "ghostsnp", true, "request and decode GHOSTSNP snapshots")
	root.AddCommand(attach)

	if err := root.ExecuteContext(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
