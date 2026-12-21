// portal-net-pair is Portal's pure-Go (CGO_ENABLED=0) pairing helper and
// open self-hosted blind relay server.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/rvabraham/portal/internal/pairing"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "relay":
		fs := flag.NewFlagSet("relay", flag.ExitOnError)
		listen := fs.String("listen", "127.0.0.1:7433", "address for the open self-hosted pairing relay")
		_ = fs.Parse(os.Args[2:])
		relay := pairing.NewRelayServer()
		url, err := relay.Start(*listen)
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-pair relay: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stdout, "%s\n", url)
		<-ctx.Done()
		_ = relay.Close()
	case "pair":
		fs := flag.NewFlagSet("pair", flag.ExitOnError)
		link := fs.String("link", "", "portal://pair?... link")
		name := fs.String("name", "portal-cli", "device display name")
		idFile := fs.String("identity", "", "path to persistent identity file")
		_ = fs.Parse(os.Args[2:])
		if *link == "" {
			fmt.Fprintln(os.Stderr, "portal-net-pair pair: --link is required")
			os.Exit(2)
		}
		id, err := pairing.LoadOrCreateIdentity(*idFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-pair pair: identity: %v\n", err)
			os.Exit(1)
		}
		pl, err := pairing.ClientPair(ctx, id, *name, *link, func(code string) {
			fmt.Fprintf(os.Stdout, "SAS verification code: %s\n", code)
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-pair pair: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stdout, "paired with %s (%s)\n", pl.Name, pl.RelayURL)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: portal-net-pair <relay|pair> [flags]")
}
