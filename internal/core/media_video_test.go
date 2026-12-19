package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func coreVideoMP4() []byte {
	box := func(name string, body []byte) []byte {
		header := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
		return append(append(header, name...), body...)
	}
	mvhd := binary.BigEndian.AppendUint32(make([]byte, 12), 1000)
	mvhd = binary.BigEndian.AppendUint32(mvhd, 1007)
	handler := box("hdlr", append(make([]byte, 8), "vide"...))
	moov := box("moov", append(box("mvhd", mvhd), box("trak", box("mdia", handler))...))
	data := append(box("ftyp", []byte("isom\x00\x00\x00\x00")), moov...)
	return append(data, box("mdat", []byte{1})...)
}

func uploadCoreVideo(t *testing.T, peer *localipc.Client, dir string) localipc.MediaUploadCommitResult {
	t.Helper()
	data := coreVideoMP4()
	p := localipc.MediaUploadBeginParams{Workspace: dir, MIME: "video/mp4", Bytes: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	begin := resultWire[localipc.MediaUploadBeginResult](t, callWire(t, peer, "begin", localipc.MediaUploadBegin, p), "begin")
	chunk := localipc.MediaUploadChunkParams{Workspace: dir, UploadID: begin.UploadID, Data: data}
	resultWire[localipc.MediaUploadChunkResult](t, callWire(t, peer, "chunk", localipc.MediaUploadChunk, chunk), "chunk")
	commit := localipc.MediaUploadCommitParams{Workspace: dir, UploadID: begin.UploadID}
	up := resultWire[localipc.MediaUploadCommitResult](t, callWire(t, peer, "commit", localipc.MediaUploadCommit, commit), "commit")
	if up.DurationMS != 1007 || up.SHA256 != p.SHA256 || up.MIME != p.MIME || up.Bytes != len(data) {
		t.Fatal("incorrect video receipt")
	}
	return up
}

func TestMediaVideoIPCNative(t *testing.T) {
	data := coreVideoMP4()
	video := map[string]any{"inlineData": map[string]any{"mimeType": "video/mp4", "data": base64.StdEncoding.EncodeToString(data)},
		"videoMetadata": map[string]any{"fps": 1.0, "endOffset": "1.007s"}}
	want := []any{[]any{video}, []any{map[string]any{"text": "continue"}}}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Contents []struct {
				Role  string
				Parts []any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		var users []any
		for _, m := range req.Contents {
			if m.Role == "user" {
				users = append(users, m.Parts)
			}
		}
		n := int(requests.Add(1))
		var expected []any
		if n <= 2 {
			expected = want[:n]
		} else {
			expected = []any{[]any{map[string]any{"text": "Continue the current task described in the summary, observing all user constraints."}}, want[1], []any{map[string]any{"text": "weak"}}}
			if n == 4 {
				expected = append(expected, []any{map[string]any{"text": "switch"}})
			}
		}
		if !reflect.DeepEqual(users, expected) {
			t.Errorf("unexpected Gemini input on request %d: %#v", n, users)
		}
		fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer server.Close()
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"g/video","provider":{"g":{"protocol":"gemini-generate-content",
		"options":{"baseURL":%q},"models":{"video":{"videoInput":true},"text":{}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
	l := newTestListener()
	c := startTestCore(t, config, l, nil, openNative)
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupMedia)
	weak := versionedPeer(t, l, localipc.GroupCore)
	up := uploadCoreVideo(t, peer, dir)
	p := localipc.StartTurnParams{Workspace: dir, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}
	q := localipc.MediaStatParams{Workspace: dir, MediaID: up.MediaID}
	sessionWireError(t, weak, "staged", localipc.MediaStat, q, "unsupported_command")
	sessionWireError(t, weak, "denied", "start_turn", p, "unsupported_command")
	start := func(peer *localipc.Client, id string) localipc.StartTurnResult {
		t.Helper()
		run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, id, "start_turn", p), id)
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), completed)
		return run
	}
	first := start(peer, "pure")
	q.TreeID = first.TreeID
	stat := resultWire[localipc.MediaStatResult](t, callWire(t, peer, "bound", localipc.MediaStat, q), "bound")
	if stat.State != "bound" || stat.DurationMS != up.DurationMS || stat.SHA256 != up.SHA256 {
		t.Fatal("video metadata lost on admission")
	}
	read := localipc.MediaReadParams{Workspace: dir, TreeID: first.TreeID, MediaID: up.MediaID, Length: len(data)}
	sessionWireError(t, weak, "denied-read", localipc.MediaRead, read, "unsupported_command")
	part := resultWire[localipc.MediaReadResult](t, callWire(t, peer, "preview", localipc.MediaRead, read), "preview")
	if !part.EOF || !bytes.Equal(part.Data, data) {
		t.Fatal("video preview changed bytes")
	}
	save := localipc.MediaExportParams{Workspace: dir, TreeID: first.TreeID, MediaID: up.MediaID, RelativePath: "movie.mp4"}
	sessionWireError(t, peer, "export", localipc.MediaExport, save, "media_not_found")
	p = localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue"}
	start(peer, "replay")
	p.Input = "weak"
	start(weak, "weak-replay")
	p.Model, p.Input = new("g/text"), "switch"
	start(peer, "switch")
	if requests.Load() != 4 {
		t.Fatal("unexpected HTTP call count")
	}
}

func TestMediaVideoWorkflowSeed(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"g/text","models":{"subagent":"g/video"},"provider":{"g":{"protocol":"gemini-generate-content",
		"options":{"baseURL":"https://example.invalid"},"models":{"text":{},"video":{"videoInput":true}}}},"chat":{"task":{"enabled":true}}}`)
	star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "")
	star.OutputModalities, planet.InputModalities = []string{"video"}, []string{"video"}
	save := workflowForCore(t, config, star, planet)
	port := []workflow.Port{{PortID: "clip", TypeID: "source", Modality: "video"}}
	save.Workflow.Nodes[1].Model = "g/text"
	save.Workflow.Nodes[1].Outputs, save.Workflow.Nodes[2].Inputs = port, port
	save.Workflow.Edges = append(save.Workflow.Edges, workflow.Edge{
		EdgeID: "clip", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "clip", InputPort: "clip",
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
	weak := versionedPeer(t, l, localipc.GroupWorkflows)
	image := localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}}
	pic := resultWire[localipc.MediaUploadResult](t, callWire(t, peer, "image", localipc.MediaUpload, image), "image")
	p := localipc.WorkflowStartParams{Workspace: dir, Input: "inspect", SeedAttachment: &localipc.SeedAttachment{PortID: "clip", MediaID: pic.MediaID},
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}}
	sessionWireError(t, peer, "wrong-kind", localipc.WorkflowStart, p, "invalid_media")
	up := uploadCoreVideo(t, peer, dir)
	p.SeedAttachment.MediaID = up.MediaID
	sessionWireError(t, weak, "denied", localipc.WorkflowStart, p, "unsupported_command")
	if len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("rejected seed opened a supervisor")
	}
	run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", localipc.WorkflowStart, p), "start")
	call := <-calls
	if call.opts.Media != nil || call.opts.ReadMedia != nil || strings.Contains(call.input, up.MediaID) {
		t.Fatal("video injected into supervisor")
	}
	close(call.done)
	waitTaskLease(t, c, run)
	stat, err := c.MediaStat(t.Context(), localipc.MediaStatParams{Workspace: dir, TreeID: run.TreeID, MediaID: up.MediaID, VideoInput: true})
	if err != nil || stat.State != "bound" || stat.SHA256 != up.SHA256 {
		t.Fatal("video seed not bound", err)
	}
}
