package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPlanetSeedMedia(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/text","models":{"subagent":"test/vision"},
		"provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},
		"models":{"text":{},"vision":{"imageInput":true}}}}}`)
	star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
	star.OutputModalities, planet.InputModalities = []string{"image"}, []string{"image"}
	save := workflowForCore(t, config, star, planet)
	w := &save.Workflow
	w.Nodes, w.TerminalIDs, w.Limits.MaxTotalAttempts = w.Nodes[1:], []string{"planet"}, 2
	w.Nodes[0].Outputs = []workflow.Port{{PortID: "photo", TypeID: "source", Modality: "image"}}
	w.Nodes[1].Inputs = []workflow.Port{{PortID: "view", TypeID: "source", Modality: "image"}}
	w.Edges[1] = workflow.Edge{EdgeID: "read", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "photo", InputPort: "view"}
	log := session.NewMemoryTreeLog()
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	saved, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("\x89PNG\r\n\x1a\n")
	up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/png", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Input: "start", MainModel: "test/text",
		Ref:            workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision},
		SeedAttachment: &localipc.SeedAttachment{PortID: "photo", MediaID: up.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	first := <-calls
	seed := driver.WorkflowAction{Action: "seed", StateSeq: first.tasks.Parent.Seq,
		Outputs: json.RawMessage(`[{"port_id":"photo","type_id":"source","modality":"image"}]`)}
	out, err := first.tasks.Dispatch(first.ctx, []driver.TaskWork{{Workflow: &seed}})
	close(first.finish)
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("seed: %+v, %v", out, err)
	}
	waitTaskLease(t, c, run)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	// Funding another supervisor and step requires a decision. A text-only
	// amendment must leave the same decision and original seed available.
	r := tree.state.workflow
	amend := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: r.PendingID(), ExpectedStateSeq: r.StateSeq,
		Action: "amend", Args: localipc.WorkflowDecisionArgs{NodeID: "planet", Model: "test/text", MaxTotalAttempts: new(3)}}
	requireCode(t, c.WorkflowDecide(amend), "modality_unsupported")
	if tree.state.workflow.HeadSeq != r.HeadSeq || len(calls) != 0 {
		t.Fatal("rejected model consumed the decision or ran a supervisor")
	}
	amend.Args.Model = "test/vision"
	if err := c.WorkflowDecide(amend); err != nil {
		t.Fatal(err)
	}
	root := <-calls
	defer close(root.finish)
	want := *tree.state.seedMedia
	step := driver.WorkflowAction{Action: "step", StateSeq: root.tasks.Parent.Seq, NodeID: "planet"}
	var turn driver.TurnOptions
	work := []driver.TaskWork{{Workflow: &step,
		RunWorkflow: func(ctx context.Context, node AdmittedNode, prompt string, _ bool, opts driver.TurnOptions) (string, error) {
			turn = opts
			if !opts.WorkflowPlanet || node.Selection.Model != "test/vision" || opts.Media == nil || *opts.Media != want ||
				opts.ReadMedia == nil || !strings.Contains(prompt, up.SHA256) || strings.Contains(prompt, up.MediaID) {
				return "", errors.New("wrong media or prompt")
			}
			if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
				return "", err
			}
			other := want
			other.MediaID = session.NewID()
			if _, err := opts.ReadMedia(ctx, other); !errors.Is(err, errMediaNotFound) {
				t.Error("accepted a different ID with the same digest")
			}
			got, err := opts.ReadMedia(ctx, want)
			if err != nil || !bytes.Equal(got, data) {
				t.Errorf("wrong seed bytes: %v", err)
			}
			return `{"outputs":[]}`, nil
		},
	}}
	path := filepath.Join(config, "platform", "v2", "media", want.WorkspaceKey, run.TreeID, up.MediaID)
	if err := os.Rename(path, path+".missing"); err != nil {
		t.Fatal(err)
	}
	head := tree.state.workflow.HeadSeq
	out, err = root.tasks.Dispatch(root.ctx, work)
	if err != nil || len(out) != 1 || !errors.Is(out[0].Err, errStorage) || tree.state.workflow.HeadSeq != head || turn.WorkflowPlanet {
		t.Fatal("missing seed must fail before admission or execution")
	}
	if err := os.Rename(path+".missing", path); err != nil {
		t.Fatal(err)
	}
	out, err = root.tasks.Dispatch(root.ctx, work)
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("step: %+v, %v", out, err)
	}
	if _, err := turn.ReadMedia(root.ctx, want); err == nil {
		t.Fatal("a completed step retained media access")
	}
	n := tree.state.workflow.Nodes["planet"]
	var row taskAdmissionRecord
	if !n.Valid || json.Unmarshal(readTree(t, log, run.TreeID)[n.AdmissionSeq-1].Payload, &row) != nil ||
		row.Media == nil || *row.Media != want || len(n.Inputs) != 1 || n.Inputs[0].AttemptNo != 1 || n.Inputs[0].SHA256 != up.SHA256 {
		t.Fatal("admission did not pin the first supervisor's seed")
	}
}
