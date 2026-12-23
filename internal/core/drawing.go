package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A rejected candidate can leave an unused callback behind. Only the
// current committed attempt is allowed to consume this turn's opportunity.
func (c *Core) offerDrawing(call *scheduledCall, opts *driver.TurnOptions) {
	t, ref := call.run.tree, call.ref
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	current := s.calls[ref.TaskID]
	if current.generateImage {
		return
	}
	// During handoff the source stays selected until receipt. Prepare only
	// the pending target's tool and check that receipt again at execution.
	binding := s.rootBackends[identityOf(current.selection)].binding
	if !binding.Drawing.Active {
		return
	}
	if call.image == nil {
		call.image = &imageGeneration{optional: true}
	}
	g := call.image
	attempt := len(current.rejectedTargets)
	var image providerapi.MediaRef
	if len(call.run.rootInputMedia) == 1 {
		image = call.run.rootInputMedia[0]
	}
	var output driver.TurnOptions
	c.requestImage(call, &output)
	opts.GenerateImage = func(ctx context.Context, args driver.ImageArguments, claim func(context.Context) error) (providerapi.Usage, error) {
		var empty providerapi.Usage
		if !args.Valid() || c.shouldWithholdInput(args.Prompt) {
			return empty, driver.InvalidSelection
		}
		if target := binding.Drawing.Dedicated; target.Model != "" {
			if err := c.verifyCompact(call.run.snapshot, target); err != nil {
				return empty, err
			}
		}
		model, err := c.drawingModel(call.run.snapshot, binding.Drawing.target(current.selection.Model))
		if err != nil {
			return empty, driver.ModalityUnsupported
		}
		request := providerapi.CompletionRequest{Model: model.ModelID, SingleAttempt: true,
			Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: args.Prompt}},
			WriteImage: func(ctx context.Context, data []byte) error {
				_, err := output.WriteImage(ctx, data)
				return err
			},
		}
		if args.UseAttachment {
			// The chat admission already checked the frozen profile and its
			// input model. Never pass the broader history reader to this call.
			if image.IsVideo() || image.TreeID != ref.TreeID ||
				image.WorkspaceKey != workspaceKey(call.run.workspaceID) ||
				!model.MediaCapabilities(c.drivers[driver.NativeID].caps).ImageInput {
				return empty, driver.ModalityUnsupported
			}
			request.Messages[0], err = providerapi.NewMediaMessage(providerapi.RoleUser, args.Prompt, image)
			if err != nil {
				return empty, driver.ModalityUnsupported
			}
			request.ReadMedia = c.mediaReader(call, image)
		}
		provider, err := providers.NewConfigured(*model)
		if err != nil {
			return empty, driver.ModelUnavailable
		}
		done := make(chan struct{})
		if err := c.claimDrawing(ctx, call, g, current.selection, attempt, claim, done); err != nil {
			return empty, err
		}
		defer close(done)
		var settle func(providerapi.Usage) error
		ctx = providers.WithModelDispatch(ctx, func() error {
			var err error
			settle, err = c.recordModelCall(call, attempt)(model.SelectionRef, model.ModelID, "drawing", model.Protocol != providerconfig.ProtocolAnthropicMessages)
			return err
		})
		result, err := providers.CompleteMeasured(ctx, provider, request)
		if settle != nil {
			// After unlock, capture a failed generation or a cancelled append.
			// Only the regular image event below can confirm success.
			defer settle(result.Usage)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if g.closed || call.image != g || ctx.Err() != nil || !c.canExecute(call) || t.lease.Load() != call.run {
			return empty, context.Canceled
		}
		_, validUsage := addBackendUsage(providerapi.Usage{}, &result.Usage)
		if err != nil || g.claim == nil || g.err != nil || result.Outcome != providerapi.CompletionComplete || !validUsage {
			return empty, driver.ImageGenerationFailed
		}
		// Only usage crosses the normal event boundary. Discard the
		// generation response's text, replay and provider diagnostics.
		receipt := outputRecord{RunID: ref.RunID, Event: driver.Event{Type: "usage", Purpose: "image", Usage: &result.Usage}}
		if err := c.commitRunning(call, driverOutput, receipt); err != nil {
			return empty, driver.ImageGenerationFailed
		}
		g.succeeded = true
		return result.Usage, nil
	}
}

func (c *Core) claimDrawing(ctx context.Context, call *scheduledCall, g *imageGeneration, selected driver.Selection, attempt int, claim func(context.Context) error, done <-chan struct{}) error {
	t, ref := call.run.tree, call.ref
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	path, err := s.parentPath(ref)
	if err != nil || ref.TaskID != ref.TreeID || t.lease.Load() != call.run || t.problem != nil ||
		g.closed || call.image != g || !c.canExecute(call) || ctx.Err() != nil ||
		s.calls[ref.TaskID].selection != selected || len(s.calls[ref.TaskID].rejectedTargets) != attempt ||
		!s.rulesReady(ref.TaskID) || !s.rootEvidence().Drawing.Active {
		return driver.TaskParentMismatch
	}
	if g.attempted {
		return driver.PermissionUnsupported
	}
	at, remaining := c.sampleBudget(call.run, s, path)
	if !remaining.available(at) || selected.Driver == driver.NativeID && (claim == nil || claim(ctx) != nil) {
		return driver.TaskBudgetExceeded
	}
	g.attempted = true
	call.hostReceipt = done
	s.noteCandidateEffect(ref.TaskID)
	return nil
}
