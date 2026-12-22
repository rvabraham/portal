// Package apiclient provides a lightweight public Go client for talking to
// a Portal or Rex server over rex.control.v1.
package apiclient

import (
	"context"

	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/protocol"
)

// Options configures a connection to a Portal/Rex control socket or URL.
type Options struct {
	Endpoint string
	Name     string
	Version  string
	Kind     string
	Platform string
}

// Client wraps a connected control session.
type Client struct {
	inner *client.Client
}

// Dial connects to the server specified by opts.
func Dial(ctx context.Context, opts Options) (*Client, error) {
	if opts.Kind == "" {
		opts.Kind = "sdk"
	}
	if opts.Name == "" {
		opts.Name = "portal-sdk"
	}
	c, err := client.Dial(ctx, client.DialOptions{
		Endpoint: opts.Endpoint,
		ClientHello: protocol.ClientHello{
			Kind:     opts.Kind,
			Name:     opts.Name,
			Version:  opts.Version,
			Platform: opts.Platform,
		},
	})
	if err != nil {
		return nil, err
	}
	return &Client{inner: c}, nil
}

// Call invokes an RPC method on the server and decodes the JSON result into out.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	return c.inner.Call(ctx, method, params, out)
}

// Events returns the server event channel for this connection.
func (c *Client) Events() <-chan protocol.Event {
	return c.inner.Events()
}

// Close closes the underlying control connection.
func (c *Client) Close() error {
	return c.inner.Close()
}
