package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const generationWebP = "RIFF....WEBPprivate fixture"

func writeGenerationConfig(t *testing.T, config, url string) {
	t.Helper()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/draw","provider":{"test":{"protocol":"openai-responses",
		"options":{"baseURL":%q},"models":{"draw":{"imageOutput":true,"imageInput":true}}}},
		"chat":{"task":{"enabled":true},"compaction":{"enabled":false}}}`, url))
}

func TestMediaGenerationNative(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(generationWebP))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Choice struct{ Type string } `json:"tool_choice"`
		}
		if requests.Add(1) != 1 || r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Choice.Type != "image_generation" {
			t.Error("unexpected generation request")
		}
		fmt.Fprintf(w, `{"status":"completed","output":[{"type":"image_generation_call","status":"completed","result":%q}]}`, encoded)
	}))
	defer server.Close()
	config, dir := t.TempDir(), t.TempDir()
	writeGenerationConfig(t, config, server.URL)
	log := historyDiskLog(t, config)
	var c *Core
	var candidate session.TreeEvent
	var confirms int
	hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
		if bytes.Contains(raw, []byte(encoded)) || bytes.Contains(raw, []byte(generationWebP)) {
			t.Error("media bytes in tree")
		}
		row, err := log.AppendEvent(ctx, id, seq, typ, raw)
		if err == nil && typ == runFinished {
			candidate = row
			return row, session.ErrTreeCommitUnknown
		}
		return row, err
	}, confirm: func(ctx context.Context, id string, row session.TreeEvent) (session.TreeEvent, error) {
		confirms++
		var end finishRecord
		if row.Seq != candidate.Seq || !bytes.Equal(row.Payload, candidate.Payload) || json.Unmarshal(row.Payload, &end) != nil || end.Media == nil {
			t.Error("wrong terminal candidate")
		} else if data, err := c.media.Read(end.Media.WorkspaceKey, id, *end.Media); err != nil || string(data) != generationWebP {
			t.Error("private copy missing during confirmation", err)
		}
		return log.ConfirmEvent(ctx, id, row)
	}}
	c = startTestCore(t, config, newTestListener(), hook, openNative)
	run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "draw", OutputModality: "image"})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	var end finishRecord
	if requests.Load() != 1 || confirms != 1 || json.Unmarshal(candidate.Payload, &end) != nil || end.Media == nil {
		t.Fatal("expected one generation and one confirmation")
	}
	stat, err := c.MediaStat(t.Context(), localipc.MediaStatParams{Workspace: dir, TreeID: run.TreeID, MediaID: end.Media.MediaID})
	if err != nil || stat.State != "bound" || stat.SHA256 != end.Media.SHA256 || stat.MIME != "image/webp" {
		t.Fatal("committed output not bound", err)
	}
}

func TestMediaGenerationFailedTurn(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeGenerationConfig(t, config, "https://example.invalid")
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "fixture rules")
	calls := make(chan workflowStarCall, 1)
	c := startTestCore(t, config, newTestListener(), session.NewMemoryTreeLog(), func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
		return workflowStarEngine{&testEngine{dir: path, store: session.NewMemory()}, calls}, nil
	})
	for _, mode := range []string{"text", "missing", "duplicate", "cancel"} {
		p := localipc.StartTurnParams{Workspace: dir, Input: mode}
		if mode != "text" {
			p.OutputModality = "image"
		}
		run, err := c.StartTurn(p)
		if err != nil {
			t.Fatal(err)
		}
		var call workflowStarCall
		select {
		case call = <-calls:
		case <-time.After(5 * time.Second):
			t.Fatal("missing root invocation", mode)
		}
		write := call.opts.WriteImage
		if (write == nil) != (mode == "text") {
			t.Fatal("writer did not match requested output")
		}
		want := failed
		var query localipc.MediaStatParams
		switch mode {
		case "text":
			want = completed
		case "duplicate", "cancel":
			ref, err := write(t.Context(), []byte(generationWebP))
			if err != nil {
				t.Fatal(err)
			}
			query = localipc.MediaStatParams{Workspace: dir, TreeID: run.TreeID, MediaID: ref.MediaID}
			if _, err := c.MediaStat(t.Context(), query); !errors.Is(err, errMediaNotFound) {
				t.Fatal("unconfirmed generation visible")
			}
			if mode == "cancel" {
				want = cancelled
				if err := c.CancelRun(localipc.RunParams(run)); err != nil {
					t.Fatal(err)
				}
			} else if _, err := write(t.Context(), []byte(generationWebP)); err == nil {
				t.Fatal("duplicate generation accepted")
			}
		}
		close(call.done)
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), want)
		if write != nil {
			if _, err := write(t.Context(), []byte(generationWebP)); err == nil {
				t.Fatal("late generation accepted")
			}
		}
		if query.MediaID != "" {
			if _, err := c.MediaStat(t.Context(), query); !errors.Is(err, errMediaNotFound) {
				t.Fatal("failed generation visible")
			}
		}
	}
}

func TestMediaGenerationPlanet(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeGenerationConfig(t, config, "https://example.invalid")
	star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
	planet.OutputModalities = []string{"image"}
	save := workflowForCore(t, config, star, planet)
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "picture", TypeID: "draft", Modality: "image"}}
	save.Workflow.Limits.MaxTotalAttempts = 2
	log := session.NewMemoryTreeLog()
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	saved, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	p := localipc.WorkflowStartParams{Workspace: dir, Input: "start",
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}}
	_, err = c.WorkflowStart(p)
	requireCode(t, err, "unsupported_command")
	if c.snapshot != nil || len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("unnegotiated generation initialized execution")
	}
	p.MediaOutput = true
	run, err := c.WorkflowStart(p)
	if err != nil {
		t.Fatal(err)
	}
	root := <-calls
	defer close(root.finish)
	var ref providerapi.MediaRef
	step := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: root.tasks.Parent.Seq, NodeID: "planet"},
		RunWorkflow: func(ctx context.Context, node AdmittedNode, _ string, _ bool, opts driver.TurnOptions) (string, error) {
			if !opts.WorkflowPlanet || opts.WriteImage == nil || opts.Media != nil || opts.Tasks.Parent != node.ParentRef {
				return "", errors.New("wrong drawing invocation")
			}
			if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
				return "", err
			}
			image, err := opts.WriteImage(ctx, []byte(generationWebP))
			ref = image
			return "", err
		}}
	out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{step})
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("step: %+v, %v", out, err)
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	node := tree.state.workflow.Nodes["planet"]
	if got, ok := tree.state.generatedImage(ref.MediaID); !ok || got != ref || !node.Valid || len(node.Outputs) != 1 || node.Outputs[0].SHA256 != ref.SHA256 {
		t.Fatal("task_end did not bind the generated image to its port")
	}
}

func TestMediaGenerationForwardVideo(t *testing.T) {
	id := session.NewID()
	s := emptyTree(id)
	root, child, rules := workflowTreeFixture(t, id)
	for _, n := range root.WorkflowGraph.Nodes {
		for _, ports := range [][]workflow.Port{n.Inputs, n.Outputs} {
			for i := range ports {
				ports[i].Modality = "video"
			}
		}
	}
	video := providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
		MIME: "video/mp4", DurationMS: 1000, Bytes: 512, SHA256: strings.Repeat("b", 64)}
	root.Media, root.SeedPortID = &video, "doc"
	projectProfileRow(t, s, runStarted, root, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}, true)
	version := workflow.Output{PortID: "doc", TypeID: "draft", Modality: "video", SHA256: video.SHA256, Bytes: video.Bytes}
	projectProfileRow(t, s, workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: []workflow.Output{version}}, true)
	attempt, err := s.workflow.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	ref := ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: s.view.Seq + 1}
	child.WorkflowAttempt, child.Media = recordWorkflowAttempt(ref, attempt), &video
	projectProfileRow(t, s, taskAdmitted, child, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: waiting, Children: []int64{ref.Seq}}, true)
	projectProfileRow(t, s, driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &ref.Seq, Selection: child.Selection, Rules: rules,
		Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}}, true)
	c := &Core{}
	call := &scheduledCall{ref: ref, run: &turn{tree: &turnTree{mu: make(treeLock, 1), state: s}}, held: true, ctx: &workContext{Context: t.Context()}}
	node, _ := s.workflow.Graph.Node("write")
	planet := &workflowPlanet{node: node, media: new(video)}
	var end outputRecord
	if err := c.stagePlanetResult(call, planet, `{"outputs":[]}`, &end); err != nil || end.Media == nil || *end.Media != video || len(end.Outputs) != 1 || end.Outputs[0] != version {
		t.Fatal("lost admitted video", err)
	}
	planet.media.MediaID = session.NewID()
	if err := c.stagePlanetResult(call, planet, `{"outputs":[]}`, &outputRecord{}); err == nil {
		t.Fatal("forwarded a different video with the same digest")
	}
}
