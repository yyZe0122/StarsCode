package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Scope the IPC command to the synchronous admission only. A driver, worker or
// continuation must never reuse the caller's settlement key.
type commandHost struct {
	*Core
	command context.Context
}

func (c *Core) CommandHost(ctx context.Context) localipc.Host { return commandHost{c, ctx} }

func (h commandHost) StartTurn(p localipc.StartTurnParams) (localipc.StartTurnResult, error) {
	return h.startTurnWithSteers(h.command, p, nil, nil)
}
