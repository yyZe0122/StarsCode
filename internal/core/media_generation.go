package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Each writer belongs to one scheduled invocation, including on task resume.
// The tree lock serializes the callback with its close when RunTurn returns.
type imageGeneration struct {
	claim     *session.MediaClaim
	err       error
	closed    bool
	optional  bool
	attempted bool
	succeeded bool
}

func (c *Core) requestImage(call *scheduledCall, opts *driver.TurnOptions) {
	g := call.image
	t, ref := call.run.tree, call.ref
	opts.WriteImage = func(ctx context.Context, data []byte) (providerapi.MediaRef, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if g.closed || t.lease.Load() != call.run || !c.canExecute(call) || call.image != g {
			return providerapi.MediaRef{}, context.Canceled
		}
		current := t.state.calls[ref.TaskID]
		switch {
		case g.claim != nil || g.err != nil:
			g.err = localipc.CommandError("invalid_media")
		case ctx.Err() != nil:
			g.err = ctx.Err()
		case t.state.active != ref.RunID || current.seq != ref.Seq || current.state != running:
			g.err = driver.TaskParentMismatch
		case !t.state.rulesReady(ref.TaskID) || !t.state.handoffReady():
			g.err = driver.RulesError
		default:
			var err error
			g.claim, err = c.stagingMedia().ReserveGeneratedImage(workspaceKey(call.run.workspaceID), ref.TreeID, data)
			g.err = mediaError(err)
		}
		if g.err != nil {
			return providerapi.MediaRef{}, g.err
		}
		return g.claim.Ref(), nil
	}
}

// Keep the invocation cancellable during the private write. Only its
// successful terminal row may subsequently transfer ownership to the tree.
func (c *Core) finishImage(call *scheduledCall, runErr error) (*providerapi.MediaRef, error) {
	g := call.image
	t := call.run.tree
	t.mu.Lock()
	g.closed = true
	t.mu.Unlock()
	switch {
	case runErr != nil:
		return nil, runErr
	case g.err != nil:
		return nil, g.err
	case !c.canExecute(call):
		return nil, interactionCancellation(call)
	case g.optional && !g.attempted:
		return nil, nil
	case g.optional && !g.succeeded:
		return nil, driver.ImageGenerationFailed
	case g.claim == nil:
		return nil, localipc.CommandError("invalid_media")
	}
	ref, err := g.claim.Publish(call.ref.TreeID)
	if err != nil {
		return nil, mediaError(err)
	}
	return &ref, nil
}

func (g *imageGeneration) release() {
	if g != nil && g.claim != nil {
		g.claim.Release()
	}
}
