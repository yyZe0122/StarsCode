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
