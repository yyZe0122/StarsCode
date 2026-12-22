package core

import (
	"context"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const workflowEffectStarted = "workflow.effect_started"

// tool_start precedes argument checks and approval. A tool commits the
// first authorized effect of this attempt just before execution. Neither
// the arguments nor a guess about the outcome belongs in this receipt.
type workflowEffectRecord struct {
	Child        workflowCallRecord `json:"child"`
	ToolStartSeq int64              `json:"tool_start_seq"`
}

func (c *Core) recordWorkflowEffect(call *scheduledCall, start int64) error {
	t := call.run.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lease.Load() != call.run || !c.canExecute(call) {
		return context.Canceled
	}
	s := t.state
	row := workflowEffectRecord{recordWorkflowCall(call.ref), start}
	if !s.matchesWorkflowTool(row) {
		return driver.BindingMismatch
	}
	if s.calls[call.ref.TaskID].workflowEffect {
		return nil
	}
	return c.commitRunning(call, workflowEffectStarted, row)
}

func (s *treeState) validWorkflowEffect(row workflowEffectRecord) bool {
	return !s.calls[row.Child.TaskID].workflowEffect && s.matchesWorkflowTool(row)
}

func (s *treeState) matchesWorkflowTool(row workflowEffectRecord) bool {
	ref := row.Child
	if s.strictAcceptance == nil || s.workflow == nil || ref.TreeID != s.view.TreeID || ref.RunID != s.active ||
		ref.TaskID != s.workflow.Nodes[s.workflow.InFlight].TaskID || ref.TaskID == s.view.TreeID {
		return false
	}
	call, tool := s.calls[ref.TaskID], s.openTools[row.ToolStartSeq]
	if call.selection.Driver != driver.NativeID || call.seq != ref.Seq || call.state != running ||
		call.mainCall <= ref.Seq || row.ToolStartSeq <= call.mainCall || s.cancelledScope(ref.TaskID) ||
		tool.task != ref.TaskID || tool.admission != ref.Seq {
		return false
	}
	switch tool.tool {
	case "write", "edit":
		return call.selection.Permission&driver.FileWrite != 0
	case "shell":
		return call.selection.Permission&driver.Shell != 0
	default:
		server, ok := strings.CutPrefix(tool.tool, "mcp_")
		return ok && server != "" && call.selection.Permission&driver.MCP != 0
	}
}

func (s *treeState) workflowWritePossible(id string, failure *providerapi.Failure) bool {
	call := s.calls[id]
	if s.strictAcceptance == nil || call.selection.Permission&driver.MutatingEffects == 0 {
		return false
	}
	if call.selection.Driver == driver.NativeID {
		return call.workflowEffect
	}
	// An official program can write without emitting any tool notification.
	// Only dispatch of the actual turn counts. A failed launch, usage probe
	// or isolated read-only follow-up cannot establish that dispatch.
	if call.mainCall == 0 {
		return false
	}
	if failure != nil && failure.Source == "codex" && call.selection.Driver == "codex" && !call.toolActivity &&
		(failure.Code == "rpc_permission" || failure.Code == "rpc_rejected") {
		return false // explicit rejection of turn/start
	}
	return true
}
