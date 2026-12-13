package core

import (
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// Only the scheduled call supplies IDs. An unmatched answer has a zero ref.
func (c *Core) recordInteractionDiagnostic(op diagnostics.Operation, ref driver.ParentRef, result diagnostics.Result) {
	level := diagnostics.Warn
	switch result {
	case diagnostics.OK:
		level = diagnostics.Info
	case diagnostics.Failed:
		level = diagnostics.Error
	}
	c.recordDiagnostic(level, op, result, diagnostics.Fields{
		TreeID: ref.TreeID, RunID: ref.RunID, TaskID: ref.TaskID,
	})
}
