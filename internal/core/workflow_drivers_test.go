package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/core/testdata"
	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func driverSeedGraph(t *testing.T, config string, star, planet agentprofile.ProfileV1, attempts int) localipc.WorkflowSaveParams {
	t.Helper()
	save := workflowForCore(t, config, star, planet)
	graph := &save.Workflow
	graph.Nodes, graph.TerminalIDs = graph.Nodes[1:], []string{"planet"}
	graph.Limits.MaxTotalAttempts = attempts
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	graph.Nodes[0].Outputs, graph.Nodes[1].Inputs = port, port
	graph.Edges[1] = workflow.Edge{EdgeID: "source", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "doc", InputPort: "doc"}
	return save
}

func driverSeedInput(attempt int) workflow.Input {
	return workflow.Input{
		NodeID: "star", AttemptNo: attempt, OutputPort: "doc", InputPort: "doc", TypeID: "draft", Modality: "text",
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(testdata.WorkflowText))), Bytes: len(testdata.WorkflowText),
	}
}

func TestWorkflowDriversSingleSlot(t *testing.T) {
	native := agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
	for _, binding := range []agentprofile.Binding{
		native, {Driver: "codex", Model: "work/vendor/model"}, {Driver: "claude", Model: claudeModel},
	} {
		t.Run(binding.Driver, func(t *testing.T) {
			var children, nativeReplies atomic.Int32
			want := driverSeedInput(1)
			f := newClaudeCase(t, func(w http.ResponseWriter, input string, last providerapi.Message) {
				if strings.HasPrefix(input, "Execute this workflow step") {
					children.Add(1)
					checkPlanetRequest(t, input, want)
					writeSelectionReply(w, `{"outputs":[]}`)
					return
				}
				if last.Role == providerapi.RoleTool {
					nativeReplies.Add(1)
				}
				star := testdata.Supervisor{Action: last.ToolCallID}
				if err := star.Advance(last.Content); err != nil {
					t.Error(err)
				} else if star.Action != "" {
					writeSelectionReply(w, "", worktreeTask(star.Action, string(star.Arguments)))
					return
				}
				writeSelectionReply(w, "done")
			})
			switch binding.Driver {
			case "codex":
				f.setBehavior(t, "workflow")
			case "claude":
				f.mode(t, claudeInstance, "turn-workflow")
			}
			star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "read the draft")
			star.Binding, planet.Binding = binding, native
			save := driverSeedGraph(t, f.config, star, planet, 2)
			c := f.open(t, f.log)
			saved, err := c.WorkflowSave(t.Context(), save)
			if err != nil {
				t.Fatal(err)
			}
			ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "start"})
			if err != nil {
				t.Fatal(err)
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)
			replies := int(nativeReplies.Load())
			switch binding.Driver {
			case "codex":
				log := codexReplies(t, f.codexCase)
				wantIDs := []string{`"state"`, `"requirements"`, `"seed"`, `"step"`, `"complete"`}
				if len(log) != len(wantIDs) {
					t.Fatalf("received %d Codex tool replies, want %v", len(log), wantIDs)
				}
				for i, id := range wantIDs {
					if log[i].ID != id {
						t.Fatalf("Codex reply %d had ID %s, want %s", i, log[i].ID, id)
					}
				}
				var requirements notebookPage
				if json.Unmarshal([]byte(codexHostReply(t, log[1])), &requirements) != nil || requirements.Section != "requirements" ||
					len(requirements.Items) != 1 || requirements.Items[0].Text != "start" || requirements.Items[0].Author != "user" {
					t.Fatal("the Codex supervisor did not receive the original user requirement")
				}
				replies = len(log) - 2
			case "claude":
				replies = len(f.decisions(t))
			}
			if replies != 3 {
				t.Fatalf("%s received %d task replies, want seed, step and complete", binding.Driver, replies)
			}
			tree := c.tree(run.TreeID)
			defer c.releaseTree(tree)
			tree.mu.Lock()
			defer tree.mu.Unlock()
			state := tree.state.workflow
			node := state.Nodes["planet"]
			if c.slotLimit != 1 || !state.Completed || state.TotalAttempts != 2 || children.Load() != 1 ||
				node.Status != workflow.NodeCompleted || node.RunID != run.RunID || !slices.Equal(node.Inputs, []workflow.Input{want}) {
				t.Fatalf("slots=%d completed=%t attempts=%d calls=%d planet=%+v", c.slotLimit, state.Completed, state.TotalAttempts, children.Load(), node)
			}
		})
	}
}

func TestCodexWorkflowInvalidToolKeepsWriteUnconfirmed(t *testing.T) {
	t.Run("full", func(t *testing.T) { checkCodexSeedRecovery(t, false, false) })
	t.Run("approval", func(t *testing.T) { checkCodexSeedRecovery(t, true, false) })
	t.Run("approval retained after config change", func(t *testing.T) { checkCodexSeedRecovery(t, true, true) })
}

func checkCodexSeedRecovery(t *testing.T, approval, relaxInstance bool) {
	t.Helper()
	call := fixtureTask(`"requirements"`, `{"action":"read","section":"requirements"}`)
	call.Tool, call.Fault, call.Expect = "task_notebook", "agent", "rpc error"
	f := newCodexTaskFixture(t, map[string]codexfixture.HostTurn{"start": {Calls: []codexfixture.HostCall{call}}})
	f.setup.Approval, f.setup.Full = approval, !approval
	var children atomic.Int32
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, input string, _ providerapi.Message) {
		children.Add(1)
		checkPlanetRequest(t, input, driverSeedInput(2))
		writeSelectionReply(w, `{"outputs":[]}`)
	})
	f.setup.Behavior = "workflow"
	f.configFor(t, provider.URL, schedulerChat(1, 2, 12, 0), "test/vendor/native", true)
	c, _ := f.open(t, f.log, worktreeTestHooks{})
	star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "read the draft")
	star.Binding = agentprofile.Binding{Driver: "codex", Model: "work/vendor/model"}
	planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
	ref := savePermissionGraph(t, c, driverSeedGraph(t, f.config, star, planet, 3))
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	finish := f.finish(t, run, failed)
	failure, pending := finish.Failure, finish.NeedsDecision
	if finish.Error != "workflow_turn_failed" || failure == nil || failure.Source != "codex" || failure.Code != "protocol_invalid" ||
		failure.RuntimeReason != "tool_identity" || failure.Check != "" ||
		pending == nil || pending.Reason != workflow.WriteUnconfirmed || pending.NodeID != "star" || pending.AttemptNo != 1 {
		t.Fatalf("wrong supervisor failure or write status: %+v / %+v", failure, pending)
	}
	replies := codexReplies(t, f.codexCase)
	if len(replies) != 1 || replies[0].ID != call.ID || replies[0].Text != `{"code":-32602,"message":"Invalid server request"}` ||
		countMethod(f.methods(t), "turn/start") != 1 || countMethod(f.methods(t), "unexpected-task-reply") != 0 {
		t.Fatal("invalid notebook caller did not get one associated rejection")
	}
	for _, row := range readTree(t, f.log, run.TreeID) {
		if strings.Contains(string(row.Payload), codexfixture.RPCSentinel) {
			t.Fatal("dynamic tool metadata leaked into the workflow")
		}
	}

	// A driver failure also cancels in-flight work. Replay must distinguish
	// that cleanup from a user's cancellation before offering continuation.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	clear(f.setup.HostTurns)
	if relaxInstance {
		// Allow Full on the instance. The original supervisor and its
		// descendants must still run with the frozen approval requirement.
		f.setup.Approval = false
		f.configFor(t, provider.URL, schedulerChat(1, 2, 12, 0), "test/vendor/native", true)
		f.setup.Approval = true
	}
	f.setBehavior(t, "workflow")
	c, _ = f.open(t, f.log, worktreeTestHooks{})
	p := localipc.WorkflowSupplementParams{Workspace: f.work, TreeID: run.TreeID}
	view, state, decision := supplementView(t, c, p)
	turns, err := c.RootTurns(t.Context(), localipc.RootTurnsParams{Workspace: f.work, TreeID: run.TreeID, HeadSeq: view.HeadSeq})
	if err != nil || len(turns.RootTurns.Turns) != 1 || turns.RootTurns.Turns[0].Failure == nil || *turns.RootTurns.Turns[0].Failure != *failure {
		t.Fatalf("replay changed the supervisor diagnostic: %v", err)
	}
	history, err := c.TaskHistory(t.Context(), localipc.TaskHistoryParams{Workspace: f.work, TreeID: run.TreeID, TaskID: run.TreeID, HeadSeq: view.HeadSeq})
	if err != nil || !slices.ContainsFunc(history.TaskHistory.Records, func(row localipc.TaskHistoryRecord) bool {
		return row.Type == "run.finished" && row.RunID == run.RunID && row.Failure != nil && *row.Failure == *failure
	}) {
		t.Fatalf("missing diagnostic in the supervisor's execution history: %v", err)
	}
	if decision == nil || decision.Reason != workflow.WriteUnconfirmed || !slices.Equal(decision.Actions, []string{"continue", "terminate"}) ||
		state.CanSeed || state.TotalAttempts != 1 || children.Load() != 0 {
		t.Fatalf("lost the original pending decision: %+v", decision)
	}
	if err := c.WorkflowDecide(localipc.WorkflowDecideParams{Workspace: f.work, TreeID: run.TreeID,
		PendingID: decision.PendingID, ExpectedStateSeq: view.StateSeq, Action: "continue"}); err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), failed)
	_, state, decision = supplementView(t, c, p)
	if !state.Completed || decision != nil || state.TotalAttempts != 3 || children.Load() != 1 || countMethod(f.methods(t), "turn/start") != 2 {
		t.Fatalf("wrong recovery outcome: %+v, pending=%+v, children=%d", state, decision, children.Load())
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	s := tree.state
	if s.selection.EffectiveTier() != s.firstRoot.EffectiveTier() || s.rootEvidence().honorsApproval(s.selection) != approval {
		t.Fatal("recovery changed the supervisor's permission tier or approval requirement")
	}
}

func checkPlanetRequest(t *testing.T, input string, want workflow.Input) {
	t.Helper()
	// The prompt adds text to the otherwise strict workflow.Input record.
	type version workflow.Input
	var prompt struct {
		NodeID string `json:"node_id"`
		Inputs []struct {
			version
			Text string
		}
	}
	if err := json.Unmarshal([]byte(input[strings.LastIndexByte(input, '\n')+1:]), &prompt); err != nil || prompt.NodeID != "planet" || len(prompt.Inputs) != 1 {
		t.Errorf("invalid planet request: %s", input)
		return
	}
	got := prompt.Inputs[0]
	if got.version != version(want) || got.Text != testdata.WorkflowText {
		t.Errorf("wrong version on the wire: %+v", got)
	}
}
