package core

import (
	"context"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Native calls this once from its leased first request. Official drivers get
// only its sealed result, before any rule injection or user input.
func (c *Core) importResolver(call *scheduledCall, backend string) driver.ResolveImport {
	var used atomic.Bool
	return func(ctx context.Context, fits func(driver.Handoff) bool, claim func(context.Context) error) (driver.Handoff, error) {
		if !used.CompareAndSwap(false, true) {
			return driver.Handoff{}, driver.InvalidHandoff
		}
		t := call.run.tree
		t.mu.Lock()
		if t.lease.Load() != call.run {
			t.mu.Unlock()
			return driver.Handoff{}, context.Canceled
		}
		a := t.state.handoffs[call.ref.RunID]
		t.mu.Unlock()
		row := compactedRecord{RunID: call.ref.RunID, TaskID: call.ref.TaskID, StartSeq: call.ref.Seq, BackendRef: backend, ConfirmationSHA256: a.record.ConfirmationSHA256}
		m := call.run.material
		check := func() (driver.TaskBudget, error) {
			if err := ctx.Err(); err != nil {
				return driver.TaskBudget{}, err
			}
			if _, id, err := directoryInfo(call.run.workspace); err != nil || id != call.run.workspaceID {
				return driver.TaskBudget{}, errWorkspaceMismatch
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.problem != nil {
				return driver.TaskBudget{}, t.problem
			}
			if t.lease.Load() != call.run || call != call.run.root || call.parent != nil || !c.canExecute(call) ||
				t.state.workspaceID != call.run.workspaceID || t.state.workspace != call.run.workspace ||
				t.state.pendingImport(row) != a.record.Delivery.Import {
				return driver.TaskBudget{}, context.Canceled
			}
			at, budget := c.sampleBudget(call.run, t.state, []string{row.TaskID})
			if !budget.available(at) {
				return driver.TaskBudget{}, driver.TaskBudgetExceeded
			}
			return driver.TaskBudget(budget), ctx.Err()
		}
		if _, err := check(); err != nil {
			return driver.Handoff{}, err
		}
		lang := call.run.promptLanguage
		job := native.Import{
			Language: lang, Blocks: m.blocks, Priority: m.priority, Empty: sharedEmptyFor(lang), Reason: m.plan.Reason,
			MaxExtractBytes: driver.MaxHandoffBytes - len(m.prefix) - 2, Check: check,
			Seal: func(summary string) (driver.Handoff, bool) {
				h, err := driver.NewHandoffFor(lang, m.prefix+handoffQuote(summary))
				return h, err == nil && (fits == nil || fits(h))
			},
		}
		if m.plan.mode() == "model" {
			job.AuthorizeModel = func(input string) (*providerconfig.Resolved, error) {
				snap, route := call.run.snapshot, m.plan.Compact
				if err := c.verifyCompact(snap, route); err != nil {
					return nil, err
				}
				model, err := snap.Resolve(route.Model)
				if err != nil {
					return nil, bindingFailure(err)
				}
				if c.shouldWithholdInput(input) {
					return nil, driver.InvalidHandoff
				}
				return model, nil
			}
			job.ModelCall = c.recordModelCall(call, 0)
			job.Measure = func(usage providerapi.Usage) error { return c.measureImport(call, usage) }
			job.SafeSummary = c.safeSharedText
		}
		h, result, err := job.Resolve(ctx, claim)
		if err != nil {
			return driver.Handoff{}, err
		}
		if c.shouldWithholdInput(h.UserMessage("")) {
			return driver.Handoff{}, driver.InvalidHandoff
		}
		if _, err := check(); err != nil {
			return driver.Handoff{}, err
		}
		row.Mode, row.Reason, row.Attempted = result.Mode, result.Reason, result.Attempted
		row.Bytes, row.SHA256 = h.Bytes(), h.SHA256()
		t.mu.Lock()
		defer t.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return driver.Handoff{}, err
		}
		if err := c.commitRunning(call, handoffCompacted, row); err != nil {
			return driver.Handoff{}, err
		}
		return h, nil
	}
}
