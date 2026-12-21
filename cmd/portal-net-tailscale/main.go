// portal-net-tailscale is Portal's pure-Go (CGO_ENABLED=0) Tailscale network
// helper implementing the rex.tailnet.tcp.v1 helper and dialer protocol.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/rvabraham/portal/internal/tailscale"
)

func main() {
	hostname := flag.String("hostname", "portal", "Tailscale node hostname")
	stateDir := flag.String("state-dir", "", "Tailscale state directory")
	controlURL := flag.String("control-url", "", "custom control server URL (e.g. Headscale)")
	authKey := flag.String("auth-key", "", "one-time auth key")
	listenAddr := flag.String("listen", "", "serve rex.tailnet.tcp.v1 on ADDR instead of stdio RPC")
	dialHelper := flag.String("dial-helper", "", "connect to a rex.tailnet.tcp.v1 helper listener at ADDR")
	dialTarget := flag.String("target", "", "target host:port for --dial-helper")
	mock := flag.Bool("mock", true, "use deterministic loopback/mock backend")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var backend tailscale.Backend
	if !*mock && tailscale.TsnetFactory != nil {
		var err error
		backend, err = tailscale.TsnetFactory(tailscale.TsnetConfig{
			Hostname:   *hostname,
			StateDir:   *stateDir,
			ControlURL: *controlURL,
			AuthKey:    *authKey,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-tailscale: tsnet init: %v\n", err)
			os.Exit(1)
		}
	} else {
		backend = tailscale.NewLoopbackBackend(*hostname)
	}
	defer backend.Close()

	if *dialHelper != "" {
		if *dialTarget == "" {
			fmt.Fprintln(os.Stderr, "portal-net-tailscale: --target is required with --dial-helper")
			os.Exit(2)
		}
		conn, err := backend.DialTailnet(ctx, *dialHelper, *dialTarget, *hostname)
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-tailscale: dial: %v\n", err)
			os.Exit(1)
		}
		defer conn.Close()
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(conn, os.Stdin); done <- struct{}{} }()
		go func() { _, _ = io.Copy(os.Stdout, conn); done <- struct{}{} }()
		<-done
		return
	}

	if *listenAddr != "" {
		bound, err := backend.ListenAddr(ctx, *listenAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "portal-net-tailscale: listen: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, bound)
		<-ctx.Done()
		return
	}

	if err := tailscale.ServeHelper(ctx, os.Stdin, os.Stdout, backend); err != nil {
		fmt.Fprintf(os.Stderr, "portal-net-tailscale: %v\n", err)
		os.Exit(1)
	}
}
