package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestNotebookWorkflowResultVersions(t *testing.T) {
	for _, share := range []bool{true, false} {
		t.Run(map[bool]string{true: "shared", false: "private"}[share], func(t *testing.T) {
			f := startResultWorkflow(t, share, workflow.Planet)
			step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
			f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, "side text", false)
			notebookWrite(t, f.root, "notes", 0, "PRIVATE independent")
			const draft = `{"outputs":[` + artifactDoc + `"text":"PRIVATE raw"}],"report":"PRIVATE summary"}`
			f.act(t, step, draft, false)
			old := f.artifact(t, "planet", "doc")
			if share {
				if f.page.Report == nil || f.page.Report.Text != "PRIVATE summary" {
					t.Fatal("missing step report")
				}
				if raw, err := f.root.book.Call(f.root.ctx, old); err != nil || !strings.Contains(raw.JSON, "PRIVATE raw") {
					t.Fatal("missing inline text", err)
				}
			} else {
				f.deny(t, old)
			}
			notebookWrite(t, f.root, "data", 0, "PRIVATE derived data")
			f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"},
				`{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE feedback","report":"PRIVATE verdict"}`, false)
			notebookWrite(t, f.root, "plan", 0, "PRIVATE derived plan")

			check := func(retired bool) {
				t.Helper()
				cold := f.checkPublicAndReplay(t)
				got, err := f.root.render(driver.WithNotebookInputs(f.root.ctx, nil, false), 8192)
				if err != nil || !strings.Contains(got, "PRIVATE independent") || strings.Contains(got, "PRIVATE derived") == retired {
					t.Fatal("wrong entries after context rebuild", err)
				}
				var summary notebookSummary
				if json.Unmarshal([]byte(got), &summary) != nil || summary.Workflow == nil {
					t.Fatal("missing workflow on rebuild")
				}
				w := summary.Workflow
				if w.StateSeq != f.page.StateSeq || w.NextAction != f.page.NextAction || w.RemainingAttempts != f.page.RemainingAttempts ||
					w.RemainingReworks["redo"] != f.page.RemainingReworks["redo"] || len(w.Nodes) != 3 {
					t.Fatal("recovery disagrees with supervision")
				}
				// The graph is ordered planet, review, side. Actual execution
				// starts with side, planet, review and later repeats planet.
				n := cold.workflow.Nodes["planet"]
				switch {
				case w.NextAction == "rework":
					if w.Nodes[0].NodeID != "review" || w.Nodes[0].ReviewSeq != f.page.Reworks[0].ReviewSeq ||
						w.Nodes[1].NodeID != "planet" || w.Nodes[2].NodeID != "side" {
						t.Fatal("lost review or ranked by node ID")
					}
				case !n.Valid:
					if strings.Contains(got, old.SHA256) || !strings.Contains(got, "invalidated") {
						t.Fatal("invalidated output survived rework")
					}
				default:
					p := w.Nodes[0]
					if p.NodeID != "planet" || p.AttemptNo != n.AttemptNo || p.AdmissionSeq != n.AdmissionSeq ||
						p.OutputAttemptNo != n.OutputAttemptNo || len(p.Outputs) != 1 || p.Outputs[0] != (notebookPort{
						PortID: old.PortID, SHA256: old.SHA256, Delivery: map[bool]string{true: "readable", false: "reference_only"}[share]}) {
						t.Fatal("same digest masked the newer production attempt")
					}
				}
				for _, section := range []string{"data", "plan"} {
					want := "PRIVATE derived " + section
					p, _ := notebookReadPage(t, f.root, section, 0)
					replayed, err := f.c.readNotebook(t.Context(), cold, section, 0)
					if err != nil || replayed.Version != 1 || p.Version != 1 || len(p.Items) != len(replayed.Items) ||
						retired && len(p.Items) != 0 || !retired && (len(p.Items) != 1 || p.Items[0].Text != want || replayed.Items[0] != p.Items[0]) {
						t.Fatal("wrong model or replay page", section, err)
					}
					ui, err := f.c.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{
						Workspace: cold.workspace, TreeID: cold.view.TreeID, HeadSeq: cold.view.Seq, Section: section, AllowWorkflows: true,
					})
					if page := ui.TaskNotebook; err != nil || page.Version != 1 || len(page.Items) != len(p.Items) || !retired && page.Items[0].Text != want {
						t.Fatal("desktop differs from model", section, err)
					}
				}
			}
			check(false)
			if share {
				parent := f.root.tasks.Parent
				run := localipc.StartTurnResult{TreeID: parent.TreeID, RunID: parent.RunID}
				if err := f.c.CancelRun(localipc.RunParams(run)); err != nil {
					t.Fatal(err)
				}
				f.root.finish <- nil
				waitTaskLease(t, f.c, run)
				view, _, pending := supplementView(t, f.c, localipc.WorkflowSupplementParams{Workspace: f.workspace, TreeID: run.TreeID})
				ui, err := f.c.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{
					Workspace: f.workspace, TreeID: run.TreeID, HeadSeq: view.HeadSeq, Section: "plan", AllowWorkflows: true,
				})
				if page := ui.TaskNotebook; err != nil || pending == nil || page.Version != 1 || len(page.Items) != 1 || page.Items[0].Text != "PRIVATE derived plan" {
					t.Fatal("valid plan lost while awaiting a decision", err)
				}
				if err := f.c.WorkflowDecide(localipc.WorkflowDecideParams{Workspace: f.workspace, TreeID: run.TreeID,
					PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue", PromptLanguage: "zh"}); err != nil {
					t.Fatal(err)
				}
				f.next(t)
			}
			f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: f.page.Reworks[0].ReviewSeq}, "", false)
			check(share)
			f.root.finish <- nil
			f.next(t)
			f.act(t, step, draft, false)
			if now := f.artifact(t, "planet", "doc"); now.AttemptNo == old.AttemptNo || now.SHA256 != old.SHA256 {
				t.Fatal("expected a new attempt with identical bytes")
			}
			check(share)
			for _, section := range []string{"data", "plan"} {
				stale := driver.NotebookArgs{Action: "write", Section: section, Text: "stale"}
				f.deny(t, stale)
				notebookWrite(t, f.root, section, 1, "PRIVATE rebuilt")
				stale.ExpectedVersion = 1
				f.deny(t, stale)
			}
			f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"}, `{"outputs":[],"review":"approved"}`, false)
			f.act(t, driver.WorkflowAction{Action: "complete"}, "", false)
			if got, err := f.root.render(f.root.ctx, 8192); err != nil || !strings.Contains(got, `"next_action":"final_answer"`) ||
				!strings.Contains(got, `"complete_requested":true`) || strings.Contains(got, `"completed":true`) {
				t.Fatal("completion request confused with settlement", err)
			}
			root := f.root.tasks.Parent
			f.root.finish <- nil
			waitTaskLease(t, f.c, localipc.StartTurnResult{TreeID: root.TreeID, RunID: root.RunID})
			cold := f.checkPublicAndReplay(t)
			if !cold.workflow.Completed {
				t.Fatal("workflow did not finish")
			}
			for _, section := range []string{"data", "plan"} {
				p, err := f.c.readNotebook(t.Context(), cold, section, 0)
				if err != nil || p.Version != 2 || len(p.Items) != 1 || p.Items[0].Text != "PRIVATE rebuilt" {
					t.Fatal("lost replacement", section, err)
				}
				ui, err := f.c.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{
					Workspace: cold.workspace, TreeID: root.TreeID, HeadSeq: cold.view.Seq, Section: section, AllowWorkflows: true,
				})
				if page := ui.TaskNotebook; err != nil || page.Version != 2 || len(page.Items) != 1 || page.Items[0].Text != "PRIVATE rebuilt" {
					t.Fatal("completed plan unavailable on desktop", section, err)
				}
			}
		})
	}
}

func TestNotebookWorkflowRecovery(t *testing.T) {
	f := startResultWorkflow(t, false, "")
	step := supplementStep(f.page.StateSeq, nil)
	start := step.RunWorkflow
	step.RunWorkflow = func(ctx context.Context, n AdmittedNode, in string, create bool, opts driver.TurnOptions) (string, error) {
		if _, err := start(ctx, n, in, create, opts); err != nil {
			return "", err
		}
		opts.Emit(driver.Event{Type: "tool_start", Tool: "write", Text: "PRIVATE parameters"})
		return "", driver.TaskBudgetExceeded
	}
	page := supplementAction(t, f.root, step, false)
	notebookWrite(t, f.root, "plan", 0, "[?] verify result")
	p := localipc.WorkflowSupplementParams{Workspace: f.workspace, TreeID: f.root.tasks.Parent.TreeID, ExpectedStateSeq: page.StateSeq}
	for _, label := range []string{"first", "middle", "latest"} {
		p.Input = label + strings.Repeat("中文<>&", 1600)
		if err := f.c.WorkflowSupplement(p); err != nil {
			t.Fatal(err)
		}
		view, _, _ := supplementView(t, f.c, p)
		p.ExpectedStateSeq = view.StateSeq
	}
	cold := f.checkPublicAndReplay(t)
	for _, budget := range []int{1024, 8192} {
		got, err := f.root.render(driver.WithNotebookInputs(f.root.ctx, nil, false), budget)
		replay, replayErr := f.c.notebookReader(t.Context(), cold).render(budget)
		var data notebookSummary
		if err != nil || replayErr != nil || got != replay || len(got) > budget || json.Unmarshal([]byte(got), &data) != nil ||
			!data.Omitted || data.Section != "requirements" || data.NextOffset == nil || *data.NextOffset != 0 || data.PendingRequirements != 3 ||
			data.RequirementsSeq != p.ExpectedStateSeq || !data.PlanNeedsReview || len(data.Items) < 4 || data.Items[0].Text != "go" ||
			data.FirstPendingSeq != data.Items[1].Seq || !strings.HasPrefix(data.Items[1].Text, "first") || !strings.HasPrefix(data.Items[2].Text, "latest") ||
			data.Items[3].Author != "model" || data.Items[3].Text != "[?] verify result" || data.Items[3].Version != 1 {
			t.Fatal("missing requirements or plan on bounded rebuild", budget, err, replayErr)
		}
		w := data.Workflow
		if w == nil || w.NextAction != "read_requirements" || w.StateSeq != p.ExpectedStateSeq || strings.Contains(got, "PRIVATE") {
			t.Fatal("unsafe or outdated frontier")
		}
		if budget == 8192 {
			if len(w.Nodes) != 1 || w.Nodes[0].PlanetFailure == nil || !w.Nodes[0].PlanetFailure.CheckToolEffects || data.VerifyBeforeRetry == "" ||
				w.Nodes[0].PlanetFailure.Reason != string(driver.TaskBudgetExceeded) || w.Nodes[0].RemainingRetries == nil || *w.Nodes[0].RemainingRetries != page.RemainingRetries["planet"] {
				t.Fatal("missing evidence of an unresolved operation")
			}
		}
	}
	supplementAck(t, f.root, p.ExpectedStateSeq, false)
	cold.selection.Permission &^= driver.Task
	if got, err := f.c.notebookReader(t.Context(), cold).render(8192); err != nil || strings.Contains(got, "planet_failure") ||
		strings.Contains(got, "verify result") || strings.Contains(got, "latest") {
		t.Fatal("recovered protected data after a downgrade", err)
	}
}

func TestNotebookWorkflowInterruptedGoal(t *testing.T) {
	for _, scenario := range []string{"cancel-after-step", "failed-after-response", "dispatch-only", "never-dispatched"} {
		t.Run(scenario, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			save := supplementGraph(t, config, false)
			log, store := historyDiskLog(t, config), session.NewMemory()
			c, _, calls := startTaskTreeCore(t, config, log, store)
			const goal = "PRIVATE first objective"
			request := localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save), Input: goal}
			run, err := c.WorkflowStart(request)
			if err != nil {
				t.Fatal(err)
			}
			root := <-calls
			defer close(root.finish)
			if scenario != "never-dispatched" {
				notebookDispatch(t, root)
			}
			delivered := scenario == "cancel-after-step" || scenario == "failed-after-response"
			switch scenario {
			case "cancel-after-step":
				supplementAction(t, root, supplementStep(root.tasks.Parent.Seq, nil), true)
				if err := c.CancelRun(localipc.RunParams(run)); err != nil {
					t.Fatal(err)
				}
			case "failed-after-response":
				root.emit(driver.Event{Type: "delta", Text: "started"})
			}
			root.finish <- errors.New("interrupted")
			waitTaskLease(t, c, run)
			p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, Input: "PRIVATE update " + strings.Repeat("中<&>", 1100)}
			view, _, pending := supplementView(t, c, p)
			if pending == nil {
				t.Fatal("missing manual continuation")
			}
			query := localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: view.HeadSeq, Section: "requirements", AllowWorkflows: true}
			local, err := c.ReadTaskNotebook(t.Context(), query)
			if page := local.TaskNotebook; err != nil || (len(page.Items) != 0) != delivered ||
				delivered && (len(page.Items) != 1 || page.Items[0].Text != goal || page.Items[0].Seq != 1) {
				t.Fatal("incorrect local goal after interruption", err)
			}
			p.ExpectedStateSeq = view.StateSeq
			if err := c.WorkflowSupplement(p); err != nil {
				t.Fatal(err)
			}
			view, state, pending := supplementView(t, c, p)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, _, calls = startTaskTreeCore(t, config, log, store)
			if err := c.WorkflowDecide(localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID,
				PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}); err != nil {
				t.Fatal(err)
			}
			next := supplementCall(t, calls)
			if strings.Contains(next.request.Input, goal) {
				t.Fatal("continuation unexpectedly repeated the root request")
			}
			text, err := next.render(driver.WithNotebookInputs(next.ctx, nil, false), 8192)
			if err != nil || strings.Contains(text, goal) != delivered || !strings.Contains(text, "PRIVATE update") {
				t.Fatal("wrong recovery after restart and compaction", err)
			}
			query.HeadSeq = taskTreeView(t, c, run.TreeID).Seq
			local, err = c.ReadTaskNotebook(t.Context(), query)
			if page := local.TaskNotebook; err != nil || len(page.Items) == 0 || (page.Items[0].Text == goal) != delivered {
				t.Fatal("wrong desktop requirements after restart", err)
			}
			supplementAck(t, next, state.RequirementsSeq, false)
			var got strings.Builder
			for offset := 0; ; {
				page, result := notebookReadPage(t, next, "requirements", offset)
				for _, item := range page.Items {
					got.WriteString(item.Text)
				}
				if result.Received == nil || result.Received() != nil {
					t.Fatal("missing receipt")
				}
				if page.NextOffset == 0 {
					break
				}
				supplementAck(t, next, state.RequirementsSeq, false)
				offset = page.NextOffset
			}
			want := p.Input
			if delivered {
				want = goal + want
			}
			if got.String() != want {
				t.Fatal("incomplete or unauthorized requirements")
			}
			supplementAck(t, next, state.RequirementsSeq, true)
			if !delivered {
				return
			}
			tree := c.tree(run.TreeID)
			defer c.releaseTree(tree)
			tree.mu.Lock()
			defer tree.mu.Unlock()
			for _, change := range []func(*treeState){
				func(s *treeState) { s.selection.Model = "test/other" },
				func(s *treeState) { s.selection.Permission &^= driver.Task },
				func(s *treeState) { s.firstBinding.Identity = "different" },
			} {
				s := *tree.state
				change(&s)
				if page, err := c.readNotebook(t.Context(), &s, "requirements", 0); err != nil || len(page.Items) != 0 {
					t.Fatal("recovered across recipients or permissions", err)
				}
			}
			c.configMu.Lock()
			c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(goal))
			c.invalidateQuotasLocked()
			c.configMu.Unlock()
			if page, err := c.readNotebook(t.Context(), tree.state, "requirements", 0); err != nil || len(page.Items) == 0 || page.Items[0].Kind != "supplement" {
				t.Fatal("reclassified objective remained visible", err)
			}
		})
	}
}
