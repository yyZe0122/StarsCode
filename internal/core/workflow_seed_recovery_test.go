package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func failedSeedRun(t *testing.T, config, dir, goal string, strict, delivered bool) (*session.SQLiteStore, *session.Store, localipc.StartTurnResult) {
	t.Helper()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 64))
	save := driverSeedGraph(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "read the draft"), 4)
	log, store := historyDiskLog(t, config), session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save), Input: goal, StrictAcceptance: strict})
	if err != nil {
		t.Fatal(err)
	}
	first := supplementCall(t, calls)
	if delivered {
		first.emit(driver.Event{Type: "delta", Text: "started"})
	}
	first.finish <- errors.New("interrupted")
	waitTaskLease(t, c, run)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	return log, store, run
}

func TestWorkflowSeedRecoveryGoal(t *testing.T) {
	for _, tc := range []struct {
		name              string
		strict, delivered bool
	}{
		{"dispatch-only", false, false}, {"responded", false, true},
		{"strict-dispatch-only", true, false}, {"strict-responded", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			const goal = "PRIVATE first objective"
			log, store, run := failedSeedRun(t, config, dir, goal, tc.strict, tc.delivered)
			c, _, calls := startTaskTreeCore(t, config, log, store)
			p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID}
			view, state, pending := supplementView(t, c, p)
			if pending == nil || pending.Reason != workflow.NoProgress || !slices.Equal(pending.Actions, []string{"continue", "terminate"}) ||
				state.CanSeed || state.TotalAttempts != 1 || state.StrictAcceptance != tc.strict || len(calls) != 0 {
				t.Fatalf("wrong pending state %+v %+v", state, pending)
			}
			decide := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}
			stale := decide
			stale.ExpectedStateSeq--
			requireCode(t, c.WorkflowDecide(stale), errWorkflowDecisionConflict)
			stale = decide
			stale.PendingID = session.NewID()
			requireCode(t, c.WorkflowDecide(stale), errWorkflowDecisionConflict)
			extra := decide
			extra.Action, extra.Args.MaxTotalAttempts = "amend", new(5)
			requireCode(t, c.WorkflowDecide(extra), errWorkflowDecisionConflict)
			if err := c.WorkflowDecide(decide); err != nil {
				t.Fatal(err)
			}
			root := supplementCall(t, calls)
			requireCode(t, c.WorkflowDecide(decide), errWorkflowDecisionConflict)
			requireAdmissionInput(t, log, root.tasks.Parent, inputUnrecorded, "")
			wantInput := goal
			if tc.delivered {
				wantInput = ""
			}
			var page workflowPage
			if err := json.Unmarshal([]byte(root.request.Input), &page); err != nil || !page.CanSeed || len(page.SeedOutputs) != 1 || root.tasks.Parent.RunID == run.RunID ||
				page.Input != wantInput || tc.delivered && !strings.Contains(page.Supervision, "seq=1") {
				t.Fatalf("wrong recovery page %+v %v", page, err)
			}
			checkGoal := func(want bool) {
				t.Helper()
				book, _ := notebookReadPage(t, root, "requirements", 0)
				if want && (len(book.Items) != 1 || book.Items[0].Seq != 1 || book.Items[0].Text != goal) || !want && len(book.Items) != 0 {
					t.Fatal("missing or invented original requirement", book.Items)
				}
			}
			checkGoal(tc.delivered)
			seed := driver.WorkflowAction{Action: "seed", StateSeq: page.StateSeq, Outputs: json.RawMessage(`[{"port_id":"doc","type_id":"draft","modality":"text","text":"draft"}]`)}
			page = supplementAction(t, root, driver.TaskWork{Workflow: &seed}, true)
			checkGoal(true)
			seed.StateSeq = page.StateSeq
			supplementAction(t, root, driver.TaskWork{Workflow: &seed}, false)
			root.finish <- nil
			next := supplementCall(t, calls)
			var auto workflowPage
			if err := json.Unmarshal([]byte(next.request.Input), &auto); err != nil || auto.CanSeed || auto.Input != "" || len(auto.Artifacts) != 1 || auto.Artifacts[0].AttemptNo != 2 ||
				!slices.Equal(auto.Ready, []string{"planet"}) {
				t.Fatal("automatic successor lost seed #2", auto, err)
			}
			supplementAction(t, next, supplementStep(auto.StateSeq, nil), true)
			next.finish <- nil
			waitTaskLease(t, c, run)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, _, _ = startTaskTreeCore(t, config, log, store)
			view, state, _ = supplementView(t, c, p)
			book, err := c.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: view.HeadSeq, Section: "requirements", AllowWorkflows: true})
			if err != nil || len(book.TaskNotebook.Items) != 1 || book.TaskNotebook.Items[0].Text != goal || book.TaskNotebook.Items[0].Seq != 1 || state.TotalAttempts != 4 || state.PendingRequirements != 0 {
				t.Fatal("wrong cold requirements or charges", book.TaskNotebook, state, err)
			}
			tree := c.tree(run.TreeID)
			defer c.releaseTree(tree)
			w := tree.state.workflow
			if star, inputs := w.Nodes["star"], w.Nodes["planet"].Inputs; star.AttemptNo != 3 || star.OutputAttemptNo != 2 || len(inputs) != 1 || inputs[0].AttemptNo != 2 {
				t.Fatal("replay changed producer or admitted input", star, inputs)
			}
		})
	}
}

func TestWorkflowSeedRecoveryRepeatedFailure(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	const goal = "PRIVATE original request"
	log, store, run := failedSeedRun(t, config, dir, goal, false, false)
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID}
	var previous localipc.WorkflowDecideParams
	for attempt := 2; attempt <= 3; attempt++ {
		c, _, calls := startTaskTreeCore(t, config, log, store)
		view, _, pending := supplementView(t, c, p)
		if pending == nil || pending.AttemptNo != attempt-1 || pending.PendingID == previous.PendingID {
			t.Fatal("missing fresh decision", pending)
		}
		if attempt == 3 {
			requireCode(t, c.WorkflowDecide(previous), errWorkflowDecisionConflict)
		}
		previous = localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}
		if err := c.WorkflowDecide(previous); err != nil {
			t.Fatal(err)
		}
		root := supplementCall(t, calls)
		if !strings.Contains(root.request.Input, goal) {
			t.Fatal("dispatch alone marked the original goal as received")
		}
		if attempt == 3 {
			root.emit(driver.Event{Type: "delta", Text: "received"})
		}
		root.finish <- errors.New("interrupted")
		waitTaskLease(t, c, run)
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	c, _, _ := startTaskTreeCore(t, config, log, store)
	view, _, pending := supplementView(t, c, p)
	if pending == nil || !slices.Equal(pending.Actions, []string{"amend", "terminate"}) {
		t.Fatal("underfunded continuation", pending)
	}
	book, err := c.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: view.HeadSeq, Section: "requirements", AllowWorkflows: true})
	if err != nil || len(book.TaskNotebook.Items) != 1 || book.TaskNotebook.Items[0].Text != goal || book.TaskNotebook.Items[0].Seq != 1 {
		t.Fatal("lost model response evidence on replay", book.TaskNotebook, err)
	}
}

func TestWorkflowSeedRecoveryPrivacy(t *testing.T) {
	for _, scenario := range []string{"withheld", "reclassified", "corrupt"} {
		t.Run(scenario, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			goal := "PRIVATE first objective"
			if scenario == "withheld" {
				goal = "Authorization: Bearer hidden-value"
			}
			log, store, run := failedSeedRun(t, config, dir, goal, false, false)
			c, _, calls := startTaskTreeCore(t, config, log, store)
			p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID}
			view, state, pending := supplementView(t, c, p)
			if pending == nil {
				t.Fatal("missing recovery decision")
			}
			decide := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}
			switch scenario {
			case "withheld":
				if state.CanSupplement || !slices.Equal(pending.Actions, []string{"terminate"}) {
					t.Fatal("withheld goal was recoverable", pending)
				}
				requireCode(t, c.WorkflowDecide(decide), "permission_unsupported")
			case "reclassified":
				tree := c.tree(run.TreeID)
				defer c.releaseTree(tree)
				s := tree.state
				for _, change := range []func(*driver.Selection, *sessionBinding){
					func(sel *driver.Selection, _ *sessionBinding) { sel.Model = "test/other" },
					func(sel *driver.Selection, _ *sessionBinding) { sel.Permission &^= driver.Task },
					func(_ *driver.Selection, b *sessionBinding) { b.Identity = "other" },
				} {
					sel, b := s.selection, s.rootEvidence()
					change(&sel, &b)
					if _, ok := s.seedRecoveryGoal(sel, b); ok {
						t.Fatal("allowed a new recipient or reduced permission")
					}
				}
				c.configMu.Lock()
				c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(goal))
				c.invalidateQuotasLocked()
				c.configMu.Unlock()
				requireCode(t, c.WorkflowDecide(decide), "invalid_input")
			case "corrupt":
				path := filepath.Join(config, "platform", "v2", "trees", run.TreeID, "inputs")
				files, err := os.ReadDir(path)
				if err != nil || len(files) != 1 {
					t.Fatal("original input missing", err)
				}
				if err := os.WriteFile(filepath.Join(path, files[0].Name()), bytes.Repeat([]byte("x"), len(goal)), 0600); err != nil {
					t.Fatal(err)
				}
				requireCode(t, c.WorkflowDecide(decide), errStorage)
			}
			after, state, pending := supplementView(t, c, p)
			if after.HeadSeq != view.HeadSeq || pending == nil || pending.PendingID != decide.PendingID || state.TotalAttempts != 1 || len(calls) != 0 {
				t.Fatal("rejection consumed or dispatched the decision")
			}
		})
	}
}

func TestWorkflowSeedRecoveryRequiresApproval(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":"https://example.invalid"},"models":{"model":{}}}},
		"permissions":{"ask":["task_notebook"]}}`)
	save := driverSeedGraph(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""), 3)
	c, _, calls := startTaskTreeCore(t, config, nil, session.NewMemory())
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save), Input: "PRIVATE original"})
	if err != nil {
		t.Fatal(err)
	}
	first := supplementCall(t, calls)
	first.finish <- errors.New("no response")
	waitTaskLease(t, c, run)
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID}
	view, state, pending := supplementView(t, c, p)
	if pending == nil || !slices.Equal(pending.Actions, []string{"terminate"}) || state.CanSupplement {
		t.Fatal("offered an action that would require automatic disclosure", pending)
	}
	decide := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}
	requireCode(t, c.WorkflowDecide(decide), "permission_unsupported")
	after, _, pending := supplementView(t, c, p)
	if after.HeadSeq != view.HeadSeq || pending == nil || pending.PendingID != decide.PendingID || len(calls) != 0 {
		t.Fatal("per-call notebook approval was bypassed")
	}
}

func TestWorkflowSeedRecoveryMedia(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/text","models":{"subagent":"test/vision"},
		"provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},
		"models":{"text":{},"vision":{"imageInput":true}}}}}`)
	star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
	star.OutputModalities, planet.InputModalities = []string{"image"}, []string{"image"}
	save := driverSeedGraph(t, config, star, planet, 2)
	save.Workflow.Nodes[0].Outputs[0].Modality = "image"
	save.Workflow.Nodes[1].Inputs[0].Modality = "image"
	log, store := historyDiskLog(t, config), session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	data := []byte("\x89PNG\r\n\x1a\n")
	up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/png", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save), Input: "start", MainModel: "test/text",
		SeedAttachment: &localipc.SeedAttachment{PortID: "doc", MediaID: up.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	first := supplementCall(t, calls)
	first.finish <- errors.New("no seed")
	waitTaskLease(t, c, run)
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID}
	view, state, pending := supplementView(t, c, p)
	if pending == nil || !slices.Equal(pending.Actions, []string{"amend", "terminate"}) || state.RemainingAttempts != 1 {
		t.Fatalf("wrong underfunded actions %+v %+v", pending, state)
	}
	decide := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: pending.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}
	requireCode(t, c.WorkflowDecide(decide), errWorkflowDecisionConflict)
	decide.Action = "amend"
	decide.Args = localipc.WorkflowDecisionArgs{NodeID: "planet", Input: "replace", MaxTotalAttempts: new(3)}
	requireCode(t, c.WorkflowDecide(decide), errWorkflowDecisionConflict)
	decide.Args = localipc.WorkflowDecisionArgs{MaxTotalAttempts: new(3)}
	if err := c.WorkflowDecide(decide); err != nil {
		t.Fatal(err)
	}
	root := supplementCall(t, calls)
	seed := driver.WorkflowAction{Action: "seed", StateSeq: root.tasks.Parent.Seq, Outputs: json.RawMessage(`[{"port_id":"other","type_id":"draft","modality":"image"}]`)}
	supplementAction(t, root, driver.TaskWork{Workflow: &seed}, false)
	seed.Outputs = json.RawMessage(`[{"port_id":"doc","type_id":"draft","modality":"image"}]`)
	page := supplementAction(t, root, driver.TaskWork{Workflow: &seed}, true)
	work := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: page.StateSeq}}
	work.RunWorkflow = func(ctx context.Context, _ AdmittedNode, _ string, _ bool, opts driver.TurnOptions) (string, error) {
		if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
			return "", err
		}
		if opts.Media == nil || opts.Media.MediaID != up.MediaID || opts.ReadMedia == nil {
			return "", errors.New("missing original attachment")
		}
		if got, err := opts.ReadMedia(ctx, *opts.Media); err != nil || !bytes.Equal(got, data) {
			return "", errors.New("incorrect original attachment")
		}
		return `{"outputs":[]}`, nil
	}
	supplementAction(t, root, work, true)
	root.finish <- nil
	waitTaskLease(t, c, run)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, _, _ = startTaskTreeCore(t, config, log, store)
	_, state, _ = supplementView(t, c, p)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	in := s.workflow.Nodes["planet"].Inputs[0]
	if ref, ok := s.workflowInputMedia(in); !ok || in.AttemptNo != 2 || ref.MediaID != up.MediaID || in.SHA256 != up.SHA256 || state.TotalAttempts != 3 {
		t.Fatal("lost media version on replay", in, ref)
	}
	in.AttemptNo = 1
	if _, ok := s.workflowInputMedia(in); ok {
		t.Fatal("accepted unpublished media version")
	}
}
