package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) recordTurnDiagnostic(op diagnostics.Operation, r *turn, result diagnostics.Result, failure ...*providerapi.Failure) {
	var fields diagnostics.Fields
	if len(failure) != 0 && result != diagnostics.Cancelled && result != diagnostics.OK {
		fields.Failure = failure[0]
	}
	// Only a claimed turn establishes both IDs, even for a valid-looking resume ID.
	if r != nil {
		fields.TreeID, fields.RunID = r.tree.id, r.id
	}
	level := diagnostics.Warn
	switch result {
	case diagnostics.OK:
		level = diagnostics.Info
	case diagnostics.Failed:
		level = diagnostics.Error
	}
	c.recordDiagnostic(level, op, result, fields)
}

func turnDiagnosticResult(err error) diagnostics.Result {
	switch {
	case err == nil:
		return diagnostics.OK
	case errors.Is(err, errStorage):
		return diagnostics.Failed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, errTeardownDeadline):
		return diagnostics.DeadlineExceeded
	case errors.Is(err, context.Canceled), errors.Is(err, errClosing):
		return diagnostics.Cancelled
	default:
		return diagnostics.Failed
	}
}

// The scheduler seals the cancellation reason before the terminal write.
// A stopped tree or a failed publication overrides the intended terminal state.
func turnFinishResult(state string, reason cancelReason, err error) diagnostics.Result {
	switch {
	case err != nil:
		return turnDiagnosticResult(err)
	case state == completed:
		return diagnostics.OK
	case state == cancelled && reason == cancelDeadline:
		return diagnostics.DeadlineExceeded
	case state == cancelled:
		return diagnostics.Cancelled
	default:
		return diagnostics.Failed
	}
}
