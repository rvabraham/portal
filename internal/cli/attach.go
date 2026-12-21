package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/protocol"
)

func newAttachCmd(gf *GlobalFlags) *cobra.Command {
	var useGhostsnp bool
	cmd := &cobra.Command{
		Use:   "attach [SESSION|BLOCK]",
		Short: "Attach interactively to a terminal block",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			if len(args) > 0 {
				ref = args[0]
			}
			return RunAttach(cmd.Context(), gf, ref, useGhostsnp, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&useGhostsnp, "ghostsnp", false, "request and validate GHOSTSNP snapshot instead of VT replay")
	return cmd
}

// RunAttach attaches stdin/stdout to a terminal block's rex.data.terminal.v1
// stream. Detach with Ctrl+] (0x1d).
func RunAttach(ctx context.Context, gf *GlobalFlags, target string, useGhostsnp bool, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var features []string
	if useGhostsnp {
		features = []string{"ghostsnp:1"}
	}
	c, err := gf.dial(ctx, features...)
	if err != nil {
		return err
	}
	defer c.Close()

	var sessRef, blockRef string
	if len(target) >= 6 && target[:6] == "block:" {
		blockRef = target
	} else {
		sessRef = target
	}
	sid, bid, err := resolveBlock(ctx, c, sessRef, blockRef)
	if err != nil {
		return err
	}
	// Ensure we own the block size while attached.
	_ = c.Call(ctx, "session.own_block", map[string]any{"session_id": sid, "block_id": bid, "mode": "take"}, &map[string]any{})

	// Put stdin in raw mode when attached to a real tty.
	var origState *term.State
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if st, err := term.MakeRaw(int(f.Fd())); err == nil {
			origState = st
			defer func() { _ = term.Restore(int(f.Fd()), origState) }()
		}
		if cols, rows, err := term.GetSize(int(f.Fd())); err == nil && cols > 0 && rows > 0 {
			_ = c.Call(ctx, brand.CreatorTerminal+".resize", map[string]any{
				"session_id": sid,
				"block_id":   bid,
				"args": map[string]any{
					"columns": cols,
					"rows":    rows,
				},
			}, &map[string]any{})
		}
		winch := make(chan os.Signal, 2)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-winch:
					if cols, rows, err := term.GetSize(int(f.Fd())); err == nil && cols > 0 && rows > 0 {
						_ = c.Call(ctx, brand.CreatorTerminal+".resize", map[string]any{
							"session_id": sid,
							"block_id":   bid,
							"args": map[string]any{
								"columns": cols,
								"rows":    rows,
							},
						}, &map[string]any{})
					}
				}
			}
		}()
	}

	var ticketRes struct {
		Ticket string `json:"ticket"`
	}
	if err := c.Call(ctx, "data.connect", map[string]any{
		"session_id":  sid,
		"block_id":    bid,
		"data_ref_id": "terminal",
		"subprotocol": brand.SubprotocolTerminal,
	}, &ticketRes); err != nil {
		return err
	}
	ticket, err := protocol.ParseTicket(ticketRes.Ticket)
	if err != nil {
		return err
	}

	ws, err := client.DialData(ctx, gf.endpoint(), brand.SubprotocolTerminal)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(ticket)); err != nil {
		return err
	}
	_, wframe, err := ws.Read(ctx)
	if err != nil {
		return err
	}
	welcome, err := protocol.DecodeWelcomeFrame(wframe)
	if err != nil {
		return fmt.Errorf("data welcome: %w", err)
	}
	noncePrefix := []byte("\x1b_rex1;" + strconv.FormatUint(welcome.Nonce, 10) + ";")

	// Read stdin -> terminal.write (Ctrl+] detaches cleanly).
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := in.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				if idx := bytes.IndexByte(chunk, 0x1d); idx >= 0 {
					if idx > 0 {
						_ = c.Call(ctx, brand.CreatorTerminal+".write", map[string]any{
							"session_id": sid,
							"block_id":   bid,
							"args": map[string]any{
								"data": string(chunk[:idx]),
							},
						}, &map[string]any{})
					}
					cancel()
					return
				}
				_ = c.Call(ctx, brand.CreatorTerminal+".write", map[string]any{
					"session_id": sid,
					"block_id":   bid,
					"args": map[string]any{
						"data": string(chunk),
					},
				}, &map[string]any{})
			}
			if rerr != nil {
				cancel()
				return
			}
		}
	}()

	// Stream server->client bytes. First frame is snapshot (GHOSTSNP or VT).
	first := true
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if first {
			first = false
			if useGhostsnp && ghostty.SnapshotValid(data) {
				t, derr := ghostty.DecodeSnapshot(data)
				if derr != nil {
					return fmt.Errorf("decode GHOSTSNP: %w", derr)
				}
				vt, ferr := t.Format("vt", false, false)
				t.Close()
				if ferr == nil {
					_, _ = out.Write(vt)
				}
				continue
			}
		}
		if bytes.HasPrefix(data, noncePrefix) {
			if msg, rest, ok := protocol.DecodeRex1(data); ok {
				if msg.Type == "child_exited" {
					time.Sleep(25 * time.Millisecond)
					return nil
				}
				if len(rest) > 0 {
					_, _ = out.Write(rest)
				}
				continue
			}
		}
		_, _ = out.Write(data)
	}
}
