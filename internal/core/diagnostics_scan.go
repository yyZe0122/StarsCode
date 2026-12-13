package core

import (
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
)

func (c *Core) recordScan(outcome injectscan.Result) {
	level, result := diagnostics.Error, diagnostics.Failed
	switch outcome {
	case injectscan.Clean:
		level, result = diagnostics.Info, diagnostics.OK
	case injectscan.MarkerDetected:
		level, result = diagnostics.Warn, diagnostics.MarkerDetected
	case injectscan.TextRejected:
		result = diagnostics.TextRejected
	}
	c.recordDiagnostic(level, diagnostics.Scan, result, diagnostics.Fields{})
}
