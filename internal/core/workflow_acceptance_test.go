package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowAcceptanceVersions(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.Planet)
	step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
	review := driver.WorkflowAction{Action: "step", NodeID: "review"}
	const text = "PRIVATE raw: before=2 after=3"
	f.act(t, step, text, false)
	old := f.artifact(t, "planet", "doc")
	if f.result.Recall.Received() != nil {
		t.Fatal("missing first delivery")
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, "unchanged", false)
	f.act(t, review, `{"outputs":[],"review":"changes_requested","review_feedback":"repair"}`, false)
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: f.page.Reworks[0].ReviewSeq}, "", false)
	f.act(t, step, text, false)
	now, receipt := f.artifact(t, "planet", "doc"), f.result.Recall
	f.requireDelivery(t, f.rebuilt(t), now, "readable", 0)
	f.act(t, review, `{"outputs":[],"review":"approved"}`, false)
	if !f.page.CanComplete || f.page.Acceptance != nil || now.AttemptNo != 2 || now.SHA256 != old.SHA256 {
		t.Fatal("bad rework or premature acceptance")
	}
	check := driver.WorkflowCheck{RequirementSeq: 1, Verdict: "verified", Basis: "PRIVATE compared 2 and 3, the delta is 1",
		EvidenceRef: &driver.WorkflowEvidenceRef{NodeID: "planet", AttemptNo: 2, PortID: "doc"}}
	reject := func(items ...driver.WorkflowCheck) {
		t.Helper()
		f.act(t, driver.WorkflowAction{Action: "complete", Checks: items}, "", true)
		if f.page.Acceptance != nil || !f.page.CanComplete {
			t.Fatal("invalid check changed acceptance")
		}
	}
	reject(check)
	if receipt.Received() != nil {
		t.Fatal("missing current delivery")
	}
	reject(check, check)
	for _, mutate := range []func(*driver.WorkflowCheck){
		func(i *driver.WorkflowCheck) { i.RequirementSeq = f.page.StateSeq },
		func(i *driver.WorkflowCheck) { i.EvidenceRef.AttemptNo-- },
		func(i *driver.WorkflowCheck) { i.EvidenceRef.PortID = "other" },
		func(i *driver.WorkflowCheck) { i.EvidenceRef = nil },
		func(i *driver.WorkflowCheck) { i.Basis = " " },
		func(i *driver.WorkflowCheck) { i.Basis = text },
		func(i *driver.WorkflowCheck) { i.Basis = "Authorization: Bearer private-value" },
	} {
		bad := check
		bad.EvidenceRef = new(*check.EvidenceRef)
		mutate(&bad)
		reject(bad)
	}
	p := localipc.WorkflowSupplementParams{Workspace: f.workspace, TreeID: f.root.tasks.Parent.TreeID}
	for _, input := range []string{"make it smaller", "confirm the output format"} {
		p.ExpectedStateSeq, p.Input = f.page.StateSeq, input
		if err := f.c.WorkflowSupplement(p); err != nil {
			t.Fatal(err)
		}
		f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	}
	_, read := notebookReadPage(t, f.root, "requirements", 0)
	if read.Received() != nil {
		t.Fatal("missing requirements receipt")
	}
	f.page = supplementAck(t, f.root, f.page.RequirementsSeq, true)
	f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	req := f.page.Requirements
	if len(req) != 3 || req[0].RequirementSeq != 1 || req[2].RequirementSeq != f.page.RequirementsSeq {
		t.Fatal("lost a requirement after acknowledgement")
	}
	action := driver.WorkflowAction{Action: "complete", Checks: []driver.WorkflowCheck{
		{RequirementSeq: req[1].RequirementSeq, Verdict: "failed", Basis: "PRIVATE size increased"}, check,
	}}
	f.act(t, action, "", false)
	want := localipc.WorkflowAcceptance{Verified: 1, Unverified: 1, Failed: 1}
	if f.page.NextAction != "final_answer" || !f.page.CompleteRequested || f.page.Acceptance == nil || *f.page.Acceptance != want ||
		f.page.Requirements[2].Verdict != "unverified" || strings.Contains(f.result.Text, "PRIVATE compared") {
		t.Fatal("wrong completion receipt")
	}
	if f.page.Access.Task || f.page.Access.Notebook || len(f.page.AvailableActions) != 0 || f.page.Example != nil || f.page.Usage != nil {
		t.Fatal("completion receipt still offers tools")
	}
	view, state, _ := supplementView(t, f.c, p)
	if state.Completed || !state.CompleteRequested || state.Acceptance == nil || *state.Acceptance != want {
		t.Fatal("incorrect completion request")
	}
	rendered, err := f.root.render(f.root.ctx, 8192)
	cold := f.checkPublicAndReplay(t)
	checkAcceptanceReplay(t, f)
	recovered, replayErr := f.c.notebookReader(t.Context(), cold).render(8192)
	if err != nil || replayErr != nil || rendered != recovered || !strings.Contains(rendered, "PRIVATE compared") || !strings.Contains(rendered, "final_answer") {
		t.Fatal("missing acceptance on recovery", err, replayErr)
	}
	f.requireDelivery(t, recovered, now, "delivered", 0)
	f.root.finish <- nil
	waitTaskLease(t, f.c, localipc.StartTurnResult{TreeID: p.TreeID, RunID: f.root.tasks.Parent.RunID})
	after, settled, _ := supplementView(t, f.c, p)
	if !settled.Completed || settled.CompleteRequested || !reflect.DeepEqual(state.Acceptance, settled.Acceptance) || after.StateSeq <= view.StateSeq {
		t.Fatal("settled tally changed")
	}
	cold = f.checkPublicAndReplay(t)
	progress, err := f.c.readNotebook(t.Context(), cold, "progress", 0)
	raw, _ := json.Marshal(progress)
	if err != nil || !strings.Contains(string(raw), check.Basis) || !strings.Contains(string(raw), now.SHA256) || strings.Count(string(raw), `"kind":"acceptance","author":"core"`) != 3 {
		t.Fatal("private progress lost the per-requirement basis", err)
	}
	f.c.configMu.Lock()
	f.c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(text))
	f.c.invalidateQuotasLocked()
	f.c.configMu.Unlock()
	progress, err = f.c.readNotebook(t.Context(), cold, "progress", 0)
	raw, _ = json.Marshal(progress)
	if err != nil || strings.Contains(string(raw), check.Basis) {
		t.Fatal("withheld evidence remained visible via its derivative")
	}
}

func TestWorkflowAcceptanceStrict(t *testing.T) {
	for _, finding := range []bool{false, true} {
		config, dir := t.TempDir(), t.TempDir()
		save := supplementGraph(t, config, false)
		log := memorySQLite(t)
		c, l, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save),
			Input: "review both changes", PromptLanguage: "zh", StrictAcceptance: true})
		if err != nil {
			t.Fatal(err)
		}
		f := &resultWorkflow{workspace: dir, c: c, l: l, log: log, calls: calls}
		f.next(t)
		f.act(t, driver.WorkflowAction{Action: "complete"}, "", true)
		reply := `{"outputs":[],"review":"approved"}`
		if finding {
			reply = `{"outputs":[],"review":"changes_requested"}`
		}
		f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, reply, false)
		p := localipc.WorkflowSupplementParams{TreeID: run.TreeID, Workspace: dir, Input: "PRIVATE check rollback"}
		add := func() {
			t.Helper()
			p.ExpectedStateSeq = f.page.StateSeq
			if err := c.WorkflowSupplement(p); err != nil {
				t.Fatal(err)
			}
		}
		approve := func(decision string, during func(), ok bool, seq int64) {
			t.Helper()
			a := driver.WorkflowAction{Action: "complete", StateSeq: f.page.StateSeq, Checks: []driver.WorkflowCheck{
				{RequirementSeq: seq, Verdict: "unverified", Basis: "PRIVATE no reproduction"},
			}}
			out := make(chan []driver.TaskResult, 1)
			go func() { out <- dispatchTaskResults(f.root.tasks, f.root.ctx, []driver.TaskWork{{Workflow: &a}}) }()
			request := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
			d, err := c.GetInteraction(request)
			if err != nil || d.Interaction.Effects == nil || *d.Interaction.Effects != 0 || !strings.Contains(d.Interaction.Summary, "PRIVATE no reproduction") ||
				!strings.Contains(d.Interaction.Summary, "用户要求") || !strings.Contains(d.Interaction.Summary, "恒星") {
				t.Fatal("unbound or opaque gap approval", err)
			}
			if during != nil {
				during()
			}
			if err := answerFixture(c, request, decision); err != nil {
				t.Fatal(err)
			}
			result := <-out
			f.page = workflowPage{}
			if len(result) != 1 || (result[0].Err == nil) != ok || json.Unmarshal([]byte(result[0].Text), &f.page) != nil ||
				f.page.CompleteRequested != ok || (f.page.Acceptance != nil) != ok || strings.Contains(result[0].Text, "PRIVATE") {
				t.Fatal("wrong approval settlement", result)
			}
			if err := answerFixture(c, request, "allow"); err == nil {
				t.Fatal("approval reused")
			}
		}
		if !finding {
			approve("deny", nil, false, 1)
			approve("allow", add, false, 1)
		} else {
			add()
			f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
		}
		if !f.page.StrictAcceptance || f.page.PendingRequirements != 1 || f.page.CanComplete {
			t.Fatal("stale approval escaped the new requirement")
		}
		_, read := notebookReadPage(t, f.root, "requirements", 0)
		if read.Received() != nil {
			t.Fatal("read receipt")
		}
		seq := f.page.RequirementsSeq
		f.page = supplementAck(t, f.root, seq, true)
		approve("allow", nil, true, seq)
		got := *f.page.Acceptance
		if got.Verified != 0 || got.Unverified+got.Failed != 2 || (got.Failed == 1) != finding || got.AcceptedGaps == finding {
			t.Fatal("incorrect strict tally", got)
		}
		cold := f.checkPublicAndReplay(t)
		checkAcceptanceReplay(t, f)
		_, progress := notebookReadPage(t, f.root, "progress", 0)
		if cold.acceptance == nil || cold.acceptance.counts != got || !strings.Contains(progress.JSON, "用户已接受缺口") {
			t.Fatal("acknowledged gaps not preserved")
		}
		if !finding {
			if err := c.CancelRun(localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID}); err != nil {
				t.Fatal(err)
			}
		}
		f.root.finish <- nil
		waitTaskLease(t, c, run)
		cold = f.checkPublicAndReplay(t)
		if cold.workflow.Completed != finding || (cold.acceptance != nil) != finding {
			t.Fatal("cancellation or mixed failure settlement lost")
		}
	}
}

// Recheck from the exact pre-commit state. In particular, an ordinary
// approval with the same interaction ID must not authorize these checks.
func checkAcceptanceReplay(t *testing.T, f *resultWorkflow) {
	t.Helper()
	s := emptyTree(f.root.tasks.Parent.TreeID)
	for _, event := range readTree(t, f.log, s.view.TreeID) {
		record, err := decodeVersionedTreeRecord(event, s.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		view, err := s.project(event.Seq, record, f.c.history)
		if err != nil {
			t.Fatal(err)
		}
		public, _, err := checkedTreePayload(view, event.Type, record, event.Payload)
		if err != nil || strings.Contains(string(public), "acceptance_sha256") {
			t.Fatal("approval binding was not private", err)
		}
		if row, ok := record.(workflowCompleteRecord); ok {
			if string(public) != "{}" {
				t.Fatal("private acceptance leaked")
			}
			reject := func(bad workflowCompleteRecord) {
				t.Helper()
				if _, err := s.project(event.Seq, bad, f.c.history); err == nil {
					t.Fatal("invalid acceptance replay")
				}
			}
			bad := row
			bad.ExpectedStateSeq--
			reject(bad)
			bad = row
			bad.Checks = bad.Checks[:1]
			reject(bad)
			bad = row
			bad.Input = nil
			reject(bad)
			if row.ApprovalID != "" {
				bad = row
				bad.ApprovalID = ""
				reject(bad)
				bad = row
				bad.Input = new(*row.Input)
				bad.Input.Ref = new(*row.Input.Ref)
				bad.Input.Ref.SHA256 = strings.Repeat("0", 64)
				reject(bad)
				s.gapApproval = workflowGapApproval{}
				reject(row)
			} else {
				bad = row
				bad.Checks[0].Evidence.ResultSeq--
				reject(bad)
			}
			return
		}
		s.applyCommitted(view, record, f.c.history, event.At)
	}
	t.Fatal("missing committed acceptance")
}
