package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestMediaTurnIPCNative(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	data, err := base64.StdEncoding.DecodeString(png)
	if err != nil {
		t.Fatal(err)
	}
	image := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + png}}
	want := []any{[]any{image}, "continue", []any{map[string]any{"type": "text", "text": "again"}, image}}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		var users []any
		for _, m := range req.Messages {
			if m.Role == "user" {
				users = append(users, m.Content)
			}
		}
		n := int(requests.Add(1))
		expected := want
		switch n {
		case 1, 2, 3:
			expected = want[:n]
		case 4:
			expected = []any{"Continue the current task described in the summary, observing all user constraints.", "continue", "again", "switch"}
		case 5:
			expected = []any{"Continue the current task described in the summary, observing all user constraints.", "continue", "again", "switch", "skip"}
		default:
			t.Errorf("unexpected request %d", n)
		}
		if !reflect.DeepEqual(users, expected) {
			t.Errorf("unexpected media or replay on HTTP request %d: %#v", n, users)
		}
		writeSelectionReply(w, "ok")
	}))
	defer server.Close()
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/vision","provider":{"test":{"options":{"baseURL":%q},
		"models":{"vision":{"imageInput":true},"text":{}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
	log, l := historyDiskLog(t, config), newTestListener()
	c := startTestCore(t, config, l, log, openNative)
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupMedia)
	upload := localipc.MediaUploadParams{Workspace: dir, MIME: "image/png", Data: data}
	up := resultWire[localipc.MediaUploadResult](t, callWire(t, peer, "up", localipc.MediaUpload, upload), "up")
	p := localipc.StartTurnParams{Workspace: dir, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}
	wrong := p
	wrong.Workspace = t.TempDir()
	sessionWireError(t, peer, "foreign", "start_turn", wrong, "media_not_found")
	wrong.Workspace, wrong.Model = dir, new("test/text")
	sessionWireError(t, peer, "no-vision", "start_turn", wrong, "modality_unsupported")
	if len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("rejected upload opened a backend or a tree")
	}
	start := func(id string, p localipc.StartTurnParams) localipc.StartTurnResult {
		t.Helper()
		run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, id, "start_turn", p), id)
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), completed)
		return run
	}
	first := start("pure", p)
	if start("pure", p) != first || requests.Load() != 1 {
		t.Fatal("duplicate receipt ran twice")
	}
	sessionWireError(t, peer, "second-tree", "start_turn", p, "media_not_found")
	requireAdmissionInput(t, log, ParentRef{TreeID: first.TreeID, RunID: first.RunID, TaskID: first.TreeID, Seq: 1}, inputUnrecorded, "")
	query := localipc.MediaStatParams{Workspace: dir, TreeID: first.TreeID, MediaID: up.MediaID}
	stat := resultWire[localipc.MediaStatResult](t, callWire(t, peer, "stat", localipc.MediaStat, query), "stat")
	if stat.State != "bound" || stat.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || stat.Bytes != len(data) {
		t.Fatal("wrong committed media")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	l = newTestListener()
	c = startTestCore(t, config, l, log, openNative)
	peer = versionedPeer(t, l, localipc.GroupCore, localipc.GroupMedia)
	resume := localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue"}
	start("replay", resume)
	p.Input, p.SessionID = "again", &first.TreeID
	start("reuse", p)
	resume.Model, resume.Input = new("test/text"), "switch"
	start("switch", resume)
	resume.Model, resume.Input, resume.SkipHistoryMedia = new("test/vision"), "skip", new(true)
	start("skip", resume)
	resume.SkipHistoryMedia = nil
	rows := readTree(t, log, first.TreeID)
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte(png)) || bytes.Contains(row.Payload, []byte("data:image")) {
			t.Fatal("media in tree payload")
		}
	}
	path := filepath.Join(config, "platform", "v2", "media", stat.WorkspaceKey, first.TreeID, up.MediaID)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, peer, "missing", "start_turn", resume, "storage_error")
	if len(readTree(t, log, first.TreeID)) != len(rows) || requests.Load() != 5 {
		t.Fatal("missing media committed or reached HTTP")
	}
}

func TestMediaTurnHandoff(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"options":{"baseURL":"https://example.invalid"},
		"models":{"model":{"imageInput":true}}}}}`)
	target := &interactionDriver{calls: make(chan interactionInvocation, 1)}
	c := startRegistryCore(t, config, startOptions{
		log: memorySQLite(t), factory: memoryFactory, history: v2DriverRules{"target": {hostTasks: true, handoff: true}},
		drivers: []driverAdapter{testAdapter("target", rootViewHandoffDriver{target})},
	})
	up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}})
	if err != nil {
		t.Fatal(err)
	}
	p := localipc.StartTurnParams{Workspace: dir, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}
	first, err := c.StartTurn(p)
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, first)
	to := localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: "target", Model: "test/model", PromptLanguage: "zh"}
	var prepared localipc.PrepareHandoffResult
	english := to
	english.PromptLanguage = ""
	if preview, err := c.PrepareHandoff(english); err != nil || !strings.HasPrefix(preview.Body, "Original image not transferred.\n") {
		t.Fatal("missing default English notice", err)
	}
	for _, body := range []*string{nil, new("edited")} {
		to.Body = body
		prepared, err = c.PrepareHandoff(to)
		if err != nil || !strings.Contains(prepared.Body, "原图未转交") || prepared.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(prepared.Body))) {
			t.Fatal("media notice missing from confirmed summary", err)
		}
	}
	next := confirmedHandoff(to, prepared, "next")
	next.Handoff.Body = "edited"
	_, err = c.StartTurn(next)
	requireCode(t, err, "invalid_handoff")
	next.Handoff.Body, next.Attachments = prepared.Body, p.Attachments
	_, err = c.StartTurn(next)
	requireCode(t, err, "invalid_handoff")
	next.Attachments = nil
	run, err := c.StartTurn(next)
	if err != nil {
		t.Fatal(err)
	}
	call := <-target.calls
	if call.opts.Media != nil || call.opts.ReadMedia != nil || call.opts.Handoff.SHA256() != prepared.SHA256 {
		t.Fatal("handoff escaped its confirmed text")
	}
	if err := call.opts.HandoffApplied(prepared.SHA256); err != nil {
		t.Fatal(err)
	}
	close(call.finish)
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
}

func TestMediaTurnClaimCommit(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"options":{"baseURL":"https://example.invalid"},
		"models":{"model":{"imageInput":true}}}}}`)
	log := memorySQLite(t)
	hook := logHook{SQLiteStore: log}
	var c *Core
	var candidate session.TreeEvent
	attempts := 0
	hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
		var start startRecord
		if typ != runStarted || json.Unmarshal(raw, &start) != nil || start.Media == nil {
			t.Fatal("expected only an admission with media")
		}
		if _, err := c.media.Read(workspaceKey(start.WorkspaceID), id, *start.Media); err != nil {
			t.Fatal("copy not published before append", err)
		}
		attempts++
		if attempts == 1 {
			return session.TreeEvent{}, session.ErrInvalidTreeInput
		}
		row, err := appendFixtureEvent(log, ctx, id, seq, typ, raw)
		if err != nil {
			t.Fatal(err)
		}
		candidate = row
		return row, session.ErrTreeCommitUnknown
	}
	hook.confirm = func(_ context.Context, _ string, row session.TreeEvent) (session.TreeEvent, error) {
		if !reflect.DeepEqual(row, candidate) {
			t.Fatal("confirmation changed the candidate")
		}
		return session.TreeEvent{}, session.ErrTreeCommitUnknown
	}
	c = startRegistryCore(t, config, startOptions{log: hook, factory: memoryFactory})
	up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}})
	if err != nil {
		t.Fatal(err)
	}
	p := localipc.StartTurnParams{Workspace: dir, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}
	for _, code := range []localipc.CommandError{errStorage, errStorage, errMediaNotFound} {
		_, err := c.StartTurn(p)
		requireCode(t, err, code)
	}
	if attempts != 2 || candidate.Seq != 1 {
		t.Fatal("definite failure must release, unknown commit must seal")
	}
}

func TestMediaTurnWorkflowSeed(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/text","models":{"subagent":"test/vision"},"provider":{"test":{
		"options":{"baseURL":"https://example.invalid"},"models":{"text":{},"vision":{"imageInput":true}}}},"chat":{"task":{"enabled":true}}}`)
	star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "")
	star.OutputModalities, planet.InputModalities = []string{"image"}, []string{"image"}
	save := workflowForCore(t, config, star, planet)
	port := []workflow.Port{{PortID: "pic", TypeID: "photo", Modality: "image"}}
	save.Workflow.Nodes[1].Model = "test/text"
	save.Workflow.Nodes[1].Outputs, save.Workflow.Nodes[2].Inputs = port, port
	save.Workflow.Edges = append(save.Workflow.Edges, workflow.Edge{
		EdgeID: "photo", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "pic", InputPort: "pic",
	})
	l, calls := newTestListener(), make(chan workflowStarCall, 1)
	c := startTestCore(t, config, l, nil, func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
		return workflowStarEngine{&testEngine{dir: path, store: session.NewMemory()}, calls}, nil
	})
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	peer := versionedPeer(t, l, localipc.GroupMedia, localipc.GroupWorkflows)
	p := localipc.WorkflowStartParams{Workspace: dir, Input: "inspect",
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}}
	sessionWireError(t, peer, "missing", localipc.WorkflowStart, p, "invalid_media")
	upload := localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}}
	up := resultWire[localipc.MediaUploadResult](t, callWire(t, peer, "up", localipc.MediaUpload, upload), "up")
	p.SeedAttachment = &localipc.SeedAttachment{PortID: "other", MediaID: up.MediaID}
	sessionWireError(t, peer, "wrong", localipc.WorkflowStart, p, "invalid_media")
	if len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("wrong port admitted a supervisor")
	}
	p.SeedAttachment.PortID = "pic"
	first := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", localipc.WorkflowStart, p), "start")
	call := <-calls
	if call.opts.Media != nil || call.opts.ReadMedia != nil || strings.Contains(call.input, up.MediaID) {
		t.Fatal("seed injected into the supervisor turn")
	}
	close(call.done)
	waitTaskLease(t, c, first)
	stat, err := c.MediaStat(t.Context(), localipc.MediaStatParams{Workspace: dir, TreeID: first.TreeID, MediaID: up.MediaID})
	if err != nil || stat.State != "bound" || stat.SHA256 != up.SHA256 {
		t.Fatal("seed not committed", err)
	}
}
