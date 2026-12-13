package core

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// EphemeralOptions configures the in-memory Core. Native ask_user is off by default.
type EphemeralOptions struct {
	EnableNativeAskUser bool
}

// StartEphemeral returns the main pipe. Closing that connection or
// cancelling ctx shuts down the Core. Close also waits for bounded cleanup.
func StartEphemeral(ctx context.Context, configDir string) (*Core, net.Conn, error) {
	return StartEphemeralWithOptions(ctx, configDir, EphemeralOptions{})
}

// StartEphemeralWithOptions hosts an in-memory Core with the selected features.
func StartEphemeralWithOptions(ctx context.Context, configDir string, opts EphemeralOptions) (*Core, net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	drivers, err := newDriverRegistry(builtinDriverAdapters()...)
	if err != nil {
		return nil, nil, err
	}
	c, err := assembleCore(configDir, drivers, startOptions{log: session.NewMemoryTreeLog()}, true)
	if err != nil {
		return nil, nil, err
	}
	if opts.EnableNativeAskUser {
		c.bindInteractions = c.interactionOptions
	}
	server, client := net.Pipe()
	c.conns[server] = struct{}{}
	c.beginLocked()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	go func() {
		defer stop()
		c.serve(server)
	}()
	return c, client, nil
}

// DialEphemeralLogs opens a separate pipe for this Core's diagnostic stream.
// ctx controls setup only. Closing the pipe leaves the main connection running.
func (c *Core) DialEphemeralLogs(ctx context.Context) (net.Conn, error) {
	if !c.ephemeral {
		return nil, localipc.CommandError("unsupported_command")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.closing {
		return nil, errClosing
	}
	server, client := net.Pipe()
	c.conns[server] = struct{}{}
	c.beginLocked()
	go func() {
		defer c.endActivity()
		_ = c.server.ServeLogs(server)
		c.mu.Lock()
		delete(c.conns, server)
		c.mu.Unlock()
	}()
	return client, nil
}
