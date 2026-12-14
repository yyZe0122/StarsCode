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
	var chats, requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Choice struct{ Type string } `json:"tool_choice"`
			Input  []json.RawMessage
			Tools  []struct{ Name string }
			Model  string
			Stream bool
		}
		if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "draw" {
			t.Error("unexpected request")
			return
		}
		if req.Stream {
			names := map[string]bool{}
			for _, tool := range req.Tools {
				names[tool.Name] = true
			}
			if req.Choice.Type != "" || !names["generate_image"] || !names["task"] || !names["list_models"] {
				t.Error("generation changed ordinary tool discovery")
			}
			item := `{"type":"message","content":[{"type":"output_text","text":"done"}]}`
			if chats.Add(1) == 1 {
				item = `{"type":"function_call","call_id":"call1","name":"generate_image","arguments":"{\"prompt\":\"sky\"}"}`
			}
			fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[%s]}}\n\n", item)
			return
		}
		if requests.Add(1) != 1 || req.Choice.Type != "image_generation" || len(req.Input) != 1 || !bytes.Contains(req.Input[0], []byte(`"sky"`)) {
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
	run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "draw", MediaOutput: true})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	var end finishRecord
	if chats.Load() != 2 || requests.Load() != 1 || confirms != 1 || json.Unmarshal(candidate.Payload, &end) != nil || end.Media == nil {
		t.Fatal("expected one generation and one confirmation")
	}
	stat, err := c.MediaStat(t.Context(), localipc.MediaStatParams{Workspace: dir, TreeID: run.TreeID, MediaID: end.Media.MediaID})
	if err != nil || stat.State != "bound" || stat.SHA256 != end.Media.SHA256 || stat.MIME != "image/webp" {
		t.Fatal("committed output not bound", err)
	}
}

func TestMediaGenerationFailedTurn(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct{ Input []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Input) != 1 {
			t.Error("invalid drawing request")
			return
		}
		switch req.Input[0].Content {
		case "missing":
			fmt.Fprint(w, `{"status":"completed","output":[]}`)
		case "rejected":
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded","message":"PRIVATE-REJECTION"}}`)
		default:
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"image_generation_call","status":"completed","result":%q}]}`,
				base64.StdEncoding.EncodeToString([]byte(generationWebP)))
		}
	}))
	defer server.Close()
	writeGenerationConfig(t, config, server.URL)
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "fixture rules")
	calls := make(chan workflowStarCall, 1)
	log := session.NewMemoryTreeLog()
	c := startTestCore(t, config, newTestListener(), log, func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
		return workflowStarEngine{&testEngine{dir: path, store: session.NewMemory()}, calls}, nil
	})
	for _, mode := range []string{"unauthorized", "text", "missing", "rejected", "duplicate", "cancel"} {
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: mode, MediaOutput: mode != "unauthorized"})
		if err != nil {
			t.Fatal(err)
		}
		var call workflowStarCall
		select {
		case call = <-calls:
		case <-time.After(5 * time.Second):
			t.Fatal("missing root invocation", mode)
		}
		generate := call.opts.GenerateImage
		if call.opts.WriteImage != nil || (generate == nil) != (mode == "unauthorized") {
			t.Fatal("wrong image admission", mode)
		}
		want, n := completed, requests.Load()
		var query localipc.MediaStatParams
		claim := func(context.Context) error { return nil }
		if generate != nil {
			if _, err := generate(t.Context(), driver.ImageArguments{Prompt: mode, UseAttachment: true}, claim); err != driver.ModalityUnsupported {
				t.Fatal("missing attachment was allowed")
			}
		}
		if mode != "text" && mode != "unauthorized" {
			n++
			results := make(chan error, 2)
			for range 2 {
				go func() {
					_, err := generate(t.Context(), driver.ImageArguments{Prompt: mode}, claim)
					results <- err
				}()
			}
			first, second := <-results, <-results
			if first == driver.PermissionUnsupported {
				first, second = second, first
			}
			if second != driver.PermissionUnsupported {
				t.Fatal("duplicate generation accepted", mode)
			}
			if mode == "missing" || mode == "rejected" {
				want = failed
				if first != driver.ImageGenerationFailed {
					t.Fatal("unexpected failure", mode, first)
				}
			} else {
				if first != nil {
					t.Fatal("image generation", first)
				}
				tree := c.tree(run.TreeID)
				tree.mu.Lock()
				id := tree.lease.Load().root.image.claim.Ref().MediaID
				tree.mu.Unlock()
				c.releaseTree(tree)
				query = localipc.MediaStatParams{Workspace: dir, TreeID: run.TreeID, MediaID: id}
				if _, err := c.MediaStat(t.Context(), query); !errors.Is(err, errMediaNotFound) {
					t.Fatal("unconfirmed generation visible")
				}
				if mode == "cancel" {
					want = cancelled
					if err := c.CancelRun(localipc.RunParams(run)); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		close(call.done)
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), want)
		if generate != nil {
			if _, err := generate(t.Context(), driver.ImageArguments{Prompt: mode}, claim); err == nil {
				t.Fatal("late generation accepted")
			}
		}
		if requests.Load() != n {
			t.Fatal("unexpected request count", mode, requests.Load(), n)
		}
		if query.MediaID != "" {
			if _, err := c.MediaStat(t.Context(), query); (err == nil) != (want == completed) {
				t.Fatal("wrong publication state", mode, err)
			}
		}
		for _, row := range readTree(t, log, run.TreeID) {
			if bytes.Contains(row.Payload, []byte("PRIVATE-REJECTION")) {
				t.Fatal("provider error in tree")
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
			if !opts.WorkflowPlanet || opts.WriteImage == nil || opts.GenerateImage != nil || opts.Media != nil || opts.Tasks.Parent != node.ParentRef {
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
