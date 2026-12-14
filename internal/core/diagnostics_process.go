package core

import (
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func (c *Core) recordGitDiagnostic(result diagnostics.Result) {
	level := diagnostics.Warn
	if result == diagnostics.OK {
		level = diagnostics.Info
	}
	c.recordDiagnostic(level, diagnostics.WorktreeGit, result, diagnostics.Fields{})
}

func (c *Core) recordReclaim(id, scope string, cleanupFailed bool) {
	switch scope {
	case proctree.Tree, proctree.RootOnly, proctree.Unconfirmed:
	default:
		return
	}
	attrs := diagnostics.Attrs{ReclaimScope: scope}
	switch id {
	case driver.NativeID, "codex", "claude", "acp", "antigravity":
		attrs.Driver = id
	}
	level, result := diagnostics.Info, diagnostics.OK
	if scope != proctree.Tree || cleanupFailed {
		level, result = diagnostics.Warn, diagnostics.ReclaimIncomplete
	}
	c.recordDiagnostic(level, diagnostics.Reclaim, result, diagnostics.Fields{Attrs: attrs})
}
