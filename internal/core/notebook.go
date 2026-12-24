package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Only the exact, echoed tool page can advance this invocation's contiguous
// prefix. Rendering, desktop reads and pages requested out of order cannot.
type notebookRead struct {
	offset  int
	through int64
	policy  *sharedReadPolicy
}

func (r *notebookRead) receive(offset int, page notebookPage, policy sharedReadPolicy) {
	// A credential change may remove a fragment from the skipped prefix.
	if r.policy != nil && !r.policy.matches(policy) {
		*r = notebookRead{}
	}
	if page.Section != "requirements" || offset != 0 && offset != r.offset {
		return
	}
	r.policy = &policy
	r.offset = offset + len(page.Items)
	r.through = max(r.through, page.through)
}

// Called under the tree lock. On a handoff the target may have registered
// the tool, but the host will not serve it before that target's receipt.
func (c *Core) taskNotebook(call *scheduledCall) (driver.Notebook, driver.NotebookContext) {
	r, ref := call.run, call.ref
	t := r.tree
	current := t.state.calls[ref.TaskID]
	b := t.state.rootEvidence()
	if pending, ok := t.state.handoffs[ref.RunID]; ok {
		b = pending.binding
	}
	if !ref.IsRoot() || call.parent != nil || call != r.root || current.generateImage ||
		!b.HostTools.NotebookRegistered || !call.adapter.caps.TaskNotebook {
		return nil, nil
	}
	selected, attempt := current.selection, len(current.rejectedTargets)
	lock := func(ctx context.Context) bool {
		if ctx.Err() != nil || call.ctx.Err() != nil {
			return false
		}
		_, id, err := directoryInfo(r.workspace)
		return err == nil && id == r.workspaceID && t.mu.lockUntil(ctx)
	}
	type operation uint8
	const (
		tool operation = iota
		rendering
		receipt
	)
	ready := func(ctx context.Context, op operation) bool {
		if ctx.Err() != nil || call.ctx.Err() != nil || t.lease.Load() != r || t.problem != nil ||
			call != r.root || call.parent != nil || call.ref != ref || !c.canExecute(call) {
			return false
		}
		s := t.state
		if s.workspaceID != r.workspaceID || s.workspace != r.workspace || s.selection != selected ||
			len(s.calls[ref.TaskID].rejectedTargets) != attempt || !s.rootEvidence().same(b) ||
			s.rootEvidence().PermissionMode != b.PermissionMode || !s.notebookReady(ref, op == rendering) ||
			r.snapshot.PermissionRules.Summary() != selected.PermissionRules {
			return false
		}
		at, budget := c.sampleBudget(r, s, []string{ref.TaskID})
		if op == receipt {
			// The request carrying this exact page already claimed its
			// step. Its time limits and all ownership checks still apply.
			budget.LimitedSteps = false
		}
		deadline, limited := ctx.Deadline()
		return budget.available(at) && (!limited || at.Before(deadline)) && ctx.Err() == nil && c.canExecute(call)
	}
	// Both the task and notebook hosts can return private pages. A tool's
	// context ends on return, so retain only its absolute deadline.
	receiptFor := func(deadline time.Time, policy sharedReadPolicy, accept func() error) func() error {
		received := false
		return func() error {
			var live context.Context = call.ctx
			if !deadline.IsZero() {
				var cancel context.CancelFunc
				live, cancel = context.WithDeadline(live, deadline)
				defer cancel()
			}
			if !lock(live) {
				return driver.NotebookFailed
			}
			defer t.mu.Unlock()
			if received || !ready(live, receipt) || !policy.matches(c.sharedReadPolicy()) {
				return driver.NotebookFailed
			}
			received = true
			return accept()
		}
	}
	call.notebookReceipt = receiptFor
	book := func(ctx context.Context, args driver.NotebookArgs) (driver.NotebookResult, error) {
		var empty driver.NotebookResult
		if !lock(ctx) {
			return empty, driver.NotebookFailed
		}
		defer t.mu.Unlock()
		if !ready(ctx, tool) {
			return empty, driver.NotebookFailed
		}
		policy := c.sharedReadPolicy()
		s := t.state
		switch args.Action {
		case "ack_requirements":
			if args.ThroughSeq > call.notebookRead.through && s.validWorkflowRead(s.workflowRead(ref, args.ThroughSeq)) {
				// A pending sequence alone does not prove the recipient can
				// see it. Reuse the read filter without issuing any receipt.
				visible := false
				err := c.notebookReader(ctx, s).walk("requirements", func(item notebookItem) bool {
					visible = item.Kind == "supplement" && item.Seq == args.ThroughSeq
					return !visible
				})
				if err == nil && visible && policy.matches(c.sharedReadPolicy()) && ready(ctx, tool) {
					return empty, driver.NotebookReadRequired
				}
				return empty, driver.NotebookFailed
			}
			return c.ackRequirements(call, args.ThroughSeq, policy)
		case "read_artifact":
			page, err := c.notebookReader(ctx, s).readArtifact(ref, args)
			if !policy.matches(c.sharedReadPolicy()) || !ready(ctx, tool) {
				return empty, driver.NotebookFailed
			}
			if err != nil {
				return empty, err
			}
			raw, _ := json.Marshal(page)
			out := driver.NotebookResult{JSON: string(raw)}
			if page.ResultSeq != 0 {
				deadline, _ := ctx.Deadline()
				out.Received = c.artifactReceipt(call, deadline, policy, []workflowArtifactPage{page})
			}
			return out, nil
		case "write":
			key := notebookKey{s.notebookTarget(), args.Section}
			if !notebookWritable(args.Section) || args.ExpectedVersion < 0 ||
				len(args.Text) > driver.MaxNotebookTextBytes || strings.ContainsRune(args.Text, 0) || !c.safeSharedText(args.Text) {
				return empty, driver.NotebookFailed
			}
			q := c.notebookReader(ctx, s)
			prior, err := q.entry(args.Section)
			if err != nil || prior.Version != s.notebook.entries[key].version {
				return empty, driver.NotebookFailed
			}
			if safe, err := q.safeBasis(s.view.Seq + 1); err != nil || !safe {
				return empty, driver.NotebookFailed
			}
			if prior.Version != args.ExpectedVersion {
				if !policy.matches(c.sharedReadPolicy()) || !ready(ctx, tool) {
					return empty, driver.NotebookFailed
				}
				return empty, driver.NotebookVersionConflict
			}
			in, err := session.NewTreeInput(ref.TreeID, ref.RunID, ref.TaskID, s.view.Seq+1, args.Text)
			if err != nil || !policy.matches(c.sharedReadPolicy()) || !ready(ctx, tool) {
				return empty, driver.NotebookFailed
			}
			row := notebookRecord{ref.RunID, ref.TaskID, ref.Seq, s.selectionSeq, s.calls[ref.TaskID].mainCall,
				args.Section, args.ExpectedVersion + 1, inputWithBody("notebook", inputRecorded, in)}
			if c.commitRunning(call, notebookUpdated, row) != nil {
				return empty, driver.NotebookFailed
			}
			raw, _ := json.Marshal(notebookPage{Section: row.Section, Version: row.Version, Items: []notebookItem{}})
			return driver.NotebookResult{JSON: string(raw)}, nil
		case "read":
			page, err := c.readNotebook(ctx, s, args.Section, args.Offset)
			if err != nil || !policy.matches(c.sharedReadPolicy()) || !ready(ctx, tool) {
				return empty, driver.NotebookFailed
			}
			raw, _ := json.Marshal(page)
			out := driver.NotebookResult{JSON: string(raw)}
			if page.Section == "requirements" && len(page.Items) > 0 {
				deadline, _ := ctx.Deadline()
				out.Received = receiptFor(deadline, policy, func() error {
					read := call.notebookRead
					read.receive(args.Offset, page, policy)
					return c.receiveRequirements(call, read)
				})
			}
			return out, nil
		default:
			return empty, driver.InvalidSelection
		}
	}
	render := func(ctx context.Context, budget int) (string, error) {
		if budget <= 0 || !r.snapshot.PermissionRules.AllowsNotebookContext() {
			return "", nil
		}
		if r.workflowProfiles != nil {
			if allowed, ask := r.snapshot.PermissionRules.WorkflowToolAccess("task"); !allowed || ask {
				return "", nil
			}
		}
		if !lock(ctx) {
			return "", driver.NotebookFailed
		}
		defer t.mu.Unlock()
		if !ready(ctx, rendering) {
			return "", driver.NotebookFailed
		}
		policy := c.sharedReadPolicy()
		data, err := c.notebookReader(ctx, t.state).render(min(budget, driver.MaxNotebookContextBytes))
		if err != nil || !policy.matches(c.sharedReadPolicy()) || !ready(ctx, rendering) {
			return "", driver.NotebookFailed
		}
		return data, nil
	}
	return book, render
}

type notebookSummary struct {
	Omitted             bool              `json:"omitted,omitempty"`
	Section             string            `json:"section,omitempty"`
	NextOffset          *int              `json:"next_offset,omitempty"`
	PendingRequirements int               `json:"pending_requirements,omitempty"`
	RequirementsSeq     int64             `json:"requirements_seq,omitempty,string"`
	FirstPendingSeq     int64             `json:"first_pending_seq,omitempty,string"`
	PlanNeedsReview     bool              `json:"plan_needs_review,omitempty"`
	VerifyBeforeRetry   string            `json:"verify_before_retry,omitempty"`
	Workflow            *notebookWorkflow `json:"workflow,omitempty"`
	Items               []notebookItem    `json:"items,omitempty"`
}

func (q notebookReader) render(budget int) (string, error) {
	q.rendering = true
	s := q.s
	call := s.calls[s.view.TreeID]
	workflowVisible := s.workflow != nil && s.supplementRecipient()
	var goal, latest, firstPending, supplement, plan notebookItem
	var progress, entries []notebookItem
	var requirementSeq int64
	var omitted, checkEffects bool
	err := q.walk("overview", func(item notebookItem) bool {
		kind := item.Kind
		// A confirmed or corrected input keeps its decision provenance.
		// Its current version still belongs with the user's requirements.
		if kind == "decision" {
			if src := s.shared.sources[item.Seq]; src.kind == "input" || src.kind == "steer" {
				kind = src.kind
			}
		}
		switch kind {
		case "input", "steer":
			requirementSeq = max(requirementSeq, item.Version)
			// The first frame already carries this request. On rebuild, only
			// suppress inputs still present in the packed Native transcript.
			own := !s.allowsShared() || item.Version == item.Seq && s.notebook.runs[s.shared.sources[item.Seq].run].owner == q.target
			if item.Kind == "input" && item.Seq == call.seq && call.mainCall == 0 || driver.NotebookInputPresent(q.ctx, item.Text, own) {
				return true
			}
			if goal.Seq == 0 {
				goal = item
			} else {
				omitted = omitted || latest.Seq != 0
				if item.Version >= latest.Version {
					latest = item
				}
			}
		case "supplement":
			switch {
			case !s.workflow.IsPendingRequirement(item.Seq):
				omitted = omitted || latest.Seq != 0
				latest = item
			case firstPending.Seq == 0:
				firstPending = item
			default:
				omitted = omitted || supplement.Seq != 0
				supplement = item
			}
		case "plan":
			plan = item
		case "notes", "data":
			entries = append(entries, item)
		case "node":
			// The structured projection below includes the producing version.
		default:
			if item.Kind == "run" && s.selection.Driver == driver.NativeID && goal.Seq == 0 ||
				item.Kind == "report" && !workflowVisible {
				return true
			}
			if item.Kind == "tool" {
				src := s.shared.sources[item.Seq]
				checkEffects = checkEffects || src.status == "unknown" || src.status == "interrupted" || src.requires != 0
			}
			// Runs, reports and shared receipts arrive in separate groups.
			// Keep only the four most recent visible events across all groups.
			progress = append(progress, item)
			slices.SortStableFunc(progress, func(a, b notebookItem) int {
				return cmp.Compare(max(b.Seq, b.Version), max(a.Seq, a.Version))
			})
			if len(progress) > 4 {
				progress, omitted = progress[:4], true
			}
		}
		return true
	})
	if err != nil {
		return "", err
	}
	var ordered []notebookItem
	for _, item := range []notebookItem{goal, latest, firstPending, supplement, plan} {
		if item.Seq != 0 {
			ordered = append(ordered, item)
		}
	}
	primary := len(ordered)
	ordered = append(ordered, progress...)
	ordered = append(ordered, entries...)

	// Reserve a complete read cursor before fitting any excerpts. A summary
	// cannot acknowledge even a supplement that fits in full.
	out := notebookSummary{Omitted: true, Section: "overview", NextOffset: new(int)}
	if workflowVisible {
		// The initial supervisor frame already carries the initial state.
		if call.mainCall == 0 && s.workflow.StateSeq == 1 {
			return "", nil
		}
		out.PendingRequirements = s.workflow.PendingRequirements()
		out.RequirementsSeq = s.workflow.RequirementsSeq
		requirementSeq = max(requirementSeq, out.RequirementsSeq, s.workflowReworkSeq)
		if out.PendingRequirements > 0 {
			out.Section, omitted = "requirements", true
		}
	} else if len(ordered) == 0 {
		return "", nil
	}
	cursor, _ := json.Marshal(out)
	if len(cursor) > budget {
		if out.PendingRequirements > 0 {
			marker := fmt.Sprintf(`{"pending_requirements":%d}`, out.PendingRequirements)
			if len(marker) <= budget {
				return marker, nil
			}
		}
		return "", nil
	}
	out.PlanNeedsReview = plan.Seq != 0 && requirementSeq > plan.Seq
	if workflowVisible {
		out.FirstPendingSeq = firstPending.Seq
		// Keep room for the objective, updates and plan even on large graphs.
		limit := budget - len(cursor) - len(`,"workflow":`)
		if primary > 0 {
			limit /= 2
		}
		var partial bool
		out.Workflow, partial = q.workflowSummary(limit)
		omitted = omitted || partial
		if out.Workflow != nil {
			checkEffects = slices.ContainsFunc(out.Workflow.Nodes, func(n notebookNode) bool {
				return n.PlanetFailure != nil && n.PlanetFailure.CheckToolEffects
			})
		}
	}
	if checkEffects {
		out.VerifyBeforeRetry = q.lang.Text("操作结果不明时，先核对状态或回执。", "Check state or receipts before retrying uncertain operations.")
	}
	base, _ := json.Marshal(out)
	if len(base) > budget {
		return string(cursor), nil
	}
	left := budget - len(base) - len(`,"items":[]`)
	for i, item := range ordered {
		if left <= 0 {
			omitted = true
			break
		}
		// Share space among the priority items first. A very small share
		// still needs room for one record's metadata and a UTF-8 excerpt.
		count := max(primary-i, min(3, len(ordered)-i))
		room := min(left, max(96, left/count))
		full := item.Text
		item.Text = handoffExcerpt(full, room, "")
		raw, _ := json.Marshal(item)
		for len(raw) > room && item.Text != "" {
			item.Text = handoffExcerpt(item.Text, len(item.Text)*room/len(raw), "")
			raw, _ = json.Marshal(item)
		}
		omitted = omitted || len(full) > len(item.Text)
		if item.Text != "" {
			out.Items = append(out.Items, item)
			left -= len(raw) + 1
		}
	}
	if !omitted {
		out.Omitted, out.Section, out.NextOffset = false, "", nil
	}
	data, _ := json.Marshal(out)
	return string(data), nil
}
