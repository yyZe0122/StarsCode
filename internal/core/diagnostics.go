package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
)

// Diagnostics are optional. Only the host supplies the generation ID.
func (c *Core) recordDiagnostic(level diagnostics.Level, op diagnostics.Operation, result diagnostics.Result, fields diagnostics.Fields) {
	if c.diag == nil {
		return
	}
	fields.InstanceID = c.InstanceID()
	c.diag.TryRecord(level, op, result, fields)
}

func (c *Core) stopDiagnostics(err error) {
	if c.diag == nil {
		return
	}
	level, result := diagnostics.Info, diagnostics.OK
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		level, result = diagnostics.Warn, diagnostics.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		level, result = diagnostics.Warn, diagnostics.Cancelled
	case err != nil:
		level, result = diagnostics.Error, diagnostics.Failed
	}
	c.recordDiagnostic(level, diagnostics.CoreStop, result, diagnostics.Fields{})
	c.diag.Close(c.cutoff)
}
