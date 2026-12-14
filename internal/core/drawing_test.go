package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func drawingTurn(t *testing.T, c *Core, p localipc.StartTurnParams, want string) localipc.StartTurnResult {
	t.Helper()
	run, err := c.StartTurn(p)
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), want)
	return run
}

func drawingReply(w http.ResponseWriter, callID string, useAttachment bool) {
	item := `{"type":"message","content":[{"type":"output_text","text":"done"}]}`
	if callID != "" {
		item = fmt.Sprintf(`{"type":"function_call","call_id":%q,"name":"generate_image","arguments":"{\"prompt\":\"blue sky\",\"use_attachment\":%t}"}`, callID, useAttachment)
	}
	fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[%s]}}\n\n", item)
}

func TestDrawingDedicatedSnapshot(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	const private = "CHAT-ONLY-INSTRUCTION"
	data := []byte{0xff, 0xd8, 0xff}
	encoded := base64.StdEncoding.EncodeToString([]byte(generationWebP))
	var chats, images atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model  string
			Stream bool
			Input  []json.RawMessage
			Tools  []struct{ Name string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		input, _ := json.Marshal(req.Input)
		if req.Stream {
			n := chats.Add(1)
			tools := map[string]bool{}
			for _, tool := range req.Tools {
				tools[tool.Name] = true
			}
			if req.Model != "self" || !tools["generate_image"] || tools["task"] || tools["list_models"] ||
				bytes.Contains(input, []byte(encoded)) || bytes.Contains(input, []byte("PRIVATE-RESPONSE")) {
				t.Error("wrong chat target, permissions or replay")
			}
			callID := ""
			if n == 1 || n == 3 {
				callID = fmt.Sprintf("call-%d", n)
			}
			drawingReply(w, callID, n == 1)
			return
		}
		n := images.Add(1)
		if req.Model != "wire-art" || r.Header.Get("Authorization") != fmt.Sprintf("Bearer key-%d", n) ||
			len(req.Input) != 1 || !bytes.Contains(input, []byte("blue sky")) || bytes.Contains(input, []byte(private)) ||
			bytes.Contains(input, []byte("data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(data))) != (n == 1) {
			t.Errorf("wrong image request %d", n)
		}
		fmt.Fprintf(w, `{"status":"completed","usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8},"output":[{"type":"message","content":[{"type":"output_text","text":"PRIVATE-RESPONSE"}]},{"type":"image_generation_call","status":"completed","result":%q}]}`, encoded)
	}))
	defer server.Close()
	configure := func(slot, key, address string) {
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"chat/self","models":{"image":%q},
			"provider":{"chat":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"self":{"imageInput":true,"imageOutput":true}}},
			"art":{"protocol":"openai-responses","options":{"baseURL":%q,"apiKey":%q},"models":{"nested/image":{"id":"wire-art","imageOutput":true,"imageInput":true}}}},
			"chat":{"task":{"enabled":false},"compaction":{"enabled":false}}}`, slot, server.URL, address, key))
	}
	configure("art/nested/image", "key-1", server.URL)
	log := historyDiskLog(t, config)
	start := func() *Core { return startTestCore(t, config, newTestListener(), log, openNative) }
	c := start()
	up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	first := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, Input: private, MediaOutput: true,
		Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}, completed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	configure("chat/self", "key-2", server.URL)
	c = start()
	next := localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "again", MediaOutput: true}
	drawingTurn(t, c, next, completed)
	if chats.Load() != 4 || images.Load() != 2 {
		t.Fatal("wrong request counts", chats.Load(), images.Load())
	}
	var count int
	for _, row := range readTree(t, log, first.TreeID) {
		if bytes.Contains(row.Payload, []byte("PRIVATE-RESPONSE")) || bytes.Contains(row.Payload, []byte("blue sky")) ||
			bytes.Contains(row.Payload, []byte(encoded)) || bytes.Contains(row.Payload, []byte("key-")) {
			t.Fatal("drawing request, secret or response leaked")
		}
		if row.Type == driverOutput {
			var output outputRecord
			if err := json.Unmarshal(row.Payload, &output); err != nil {
				t.Fatal(err)
			}
			if output.Event.Purpose == "image" && output.Event.Usage.TotalTokens == 8 {
				count++
			}
		}
	}
	if count != 2 {
		t.Fatal("missing drawing usage")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	configure("chat/self", "key-3", server.URL+"/different")
	c = start()
	_, err = c.StartTurn(next)
	requireCode(t, err, errConnectionChanged)
	if chats.Load() != 4 || images.Load() != 2 {
		t.Fatal("sent after recipient changed")
	}
}

func TestDrawingCandidates(t *testing.T) {
	for _, rejectImage := range []bool{false, true} {
		config, dir := t.TempDir(), t.TempDir()
		var chats, images atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model  string
				Stream bool
				Tools  []struct{ Name string }
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			reject := func() {
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
			}
			if !req.Stream {
				if req.Model != "art" || images.Add(1) != 1 {
					t.Error("generation retried or misrouted")
				}
				if rejectImage {
					reject()
					return
				}
				fmt.Fprintf(w, `{"status":"completed","output":[{"type":"image_generation_call","status":"completed","result":%q}]}`, base64.StdEncoding.EncodeToString([]byte(generationWebP)))
				return
			}
			n := chats.Add(1)
			var drawing bool
			for _, tool := range req.Tools {
				drawing = drawing || tool.Name == "generate_image"
			}
			if n == 1 {
				if req.Model != "text" || drawing {
					t.Error("text-only model advertised drawing")
				}
				reject()
				return
			}
			if req.Model != "art" || !drawing {
				t.Error("switched to wrong candidate or did not rebind image")
			}
			if n == 2 {
				drawingReply(w, "call", false)
			} else {
				drawingReply(w, "", false)
			}
		}))
		t.Cleanup(server.Close)
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"p/text","provider":{"p":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"text":{},"art":{"imageOutput":true},"third":{"imageOutput":true}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
		p := treeProfileTemplate(agentprofile.Star, "draw when needed")
		p.OutputModalities = []string{"text", "image"}
		p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "p/text"}
		p.Fallbacks = []agentprofile.Binding{{Driver: driver.NativeID, Model: "p/art"}, {Driver: driver.NativeID, Model: "p/third"}}
		ref := writeRootProfile(t, config, p)
		log := historyDiskLog(t, config)
		c := startTestCore(t, config, newTestListener(), log, openNative)
		want := completed
		if rejectImage {
			want = failed
		}
		run := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, ProfileRef: &ref, MediaOutput: true, Input: "draw"}, want)
		if images.Load() != 1 || chats.Load() != 3 {
			t.Fatal("unexpected retries", chats.Load(), images.Load())
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		cold := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
		requireStatus(t, cold, localipc.RunParams(run), want)
		s := cold.trees[run.TreeID].state
		if s.selection.Model != "p/art" || !s.rootEvidence().Drawing.Self || (len(s.generatedImages) == 1) == rejectImage {
			t.Fatal("incorrect cold candidate or publication")
		}
	}
}

func TestDrawingPrivateReceipt(t *testing.T) {
	id := session.NewID()
	root, _ := treeInputFixture(t, id, 1)
	identity := strings.Repeat("a", 64)
	root.Binding = sessionBinding{Identity: identity, ConfigEffects: driver.AllEffects, Compact: compactBinding{Model: root.Selection.Model, Identity: identity},
		Drawing: drawingBinding{Allowed: true, Self: true, Active: true}}
	s := emptyTree(id)
	invalid := root
	invalid.Binding.Drawing.Self = false
	projectProfileRow(t, s, runStarted, invalid, false)
	projectProfileRow(t, s, runStarted, root, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}, true)
	end := finishRecord{RunID: root.RunID, State: completed, Media: &providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID),
		TreeID: id, MediaID: session.NewID(), MIME: "image/webp", Bytes: 36, SHA256: identity}}
	projectProfileRow(t, s, runFinished, end, false)
	receipt := outputRecord{RunID: root.RunID, Event: driver.Event{Type: "usage", Purpose: "image", Usage: &providerapi.Usage{}}}
	projectProfileRow(t, s, driverOutput, receipt, true)
	projectProfileRow(t, s, driverOutput, receipt, false)
	projectProfileRow(t, s, runFinished, finishRecord{RunID: root.RunID, State: completed}, false)
	projectProfileRow(t, s, runFinished, end, true)
}

func TestDrawingAdmission(t *testing.T) {
	c, _ := mediaSelectionCore(t)
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("a", 64)
	choice := func(id string) rootChoice {
		return rootChoice{snapshot: snapshot, adapter: c.drivers[id],
			binding:  driverBinding{selection: driver.Selection{Driver: id, Model: "p/chat", Permission: driver.MutatingEffects}},
			evidence: sessionBinding{Identity: identity, ConfigEffects: driver.AllEffects}}
	}
	snapshot.Roles[providerconfig.RoleImage] = "r/vendor/draw"
	for _, id := range []string{providerconfig.CodexDriver, providerconfig.ClaudeDriver} {
		root := choice(id)
		root.adapter.kind = officialDriver
		if err := c.bindDrawing(&root, rootCandidate{}, true, false); err != nil ||
			root.evidence.HostTools != (driver.HostTools{GenerateImageRegistered: true}) ||
			root.evidence.validateAdmission(root.binding.selection, true) != nil ||
			root.evidence.validateAdmission(root.binding.selection, false) == nil {
			t.Fatal("image-only registration without Task", id, err)
		}
		root.binding.selection.BackendRef = session.NewID()
		prior := rootCandidate{prior: root.evidence, selection: root.binding.selection}
		if err := c.bindDrawing(&root, prior, false, false); err != driver.PermissionUnsupported {
			t.Fatal("lost image negotiation on registered UUID", id, err)
		}
		legacy := choice(id)
		legacy.adapter.kind = officialDriver
		legacy.binding.selection = root.binding.selection
		prior.prior = legacy.evidence
		if err := c.bindDrawing(&legacy, prior, true, false); err != nil ||
			legacy.evidence.Drawing.Allowed || legacy.evidence.HostTools.GenerateImageRegistered {
			t.Fatal("upgraded legacy UUID", id, err)
		}
	}
	for _, id := range []string{providerconfig.ACPDriver, providerconfig.AntigravityDriver} {
		root := choice(id)
		if err := c.bindDrawing(&root, rootCandidate{}, true, false); err != nil || root.evidence.Drawing.Allowed {
			t.Fatal("non-host backend received drawing", id, err)
		}
	}
	for _, ack := range []bool{false, true} {
		root := choice(driver.NativeID)
		base := rootCandidate{}
		if ack {
			base.template = &agentprofile.ProfileV1{OutputModalities: []string{"text"}}
		}
		if err := c.bindDrawing(&root, base, ack, false); err != nil || root.evidence.Drawing.Allowed {
			t.Fatal("negotiation or text-only role bypassed", err)
		}
	}
	base := rootCandidate{prior: sessionBinding{Identity: identity, Drawing: drawingBinding{Allowed: true, Self: true}}}
	preview, target := choice(driver.NativeID), choice(driver.NativeID)
	if c.bindDrawing(&preview, base, false, true) != nil || c.bindDrawing(&target, base, true, true) != nil ||
		preview.evidence.Drawing.Active || !target.evidence.Drawing.Active || target.evidence.Drawing.Self {
		t.Fatal("handoff did not bind dedicated target")
	}
	record := handoffRecord{}
	digest := record.forBinding("", preview.evidence).ConfirmationSHA256
	if digest != record.forBinding("", target.evidence).ConfirmationSHA256 {
		t.Fatal("turn negotiation changed handoff digest")
	}
	target.evidence.Drawing.Dedicated.Identity = identity
	if digest == record.forBinding("", target.evidence).ConfirmationSHA256 {
		t.Fatal("confirmation ignored changed drawing recipient")
	}
}

func TestDrawingVideoReplay(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req json.RawMessage
		if json.NewDecoder(r.Body).Decode(&req) != nil || !bytes.Contains(req, []byte("video/mp4")) || bytes.Contains(req, []byte("generate_image")) {
			t.Error("video turn or replay exposed drawing")
		}
		fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer server.Close()
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"g/video","models":{"image":"r/art"},"provider":{
		"g":{"protocol":"gemini-generate-content","options":{"baseURL":%q},"models":{"video":{"videoInput":true}}},
		"r":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"art":{"imageOutput":true}}}},
		"chat":{"compaction":{"enabled":false}}}`, server.URL, server.URL))
	c := startTestCore(t, config, newTestListener(), nil, openNative)
	data := coreVideoMP4()
	begin, err := c.MediaUploadBegin(localipc.MediaUploadBeginParams{Workspace: dir, MIME: "video/mp4", Bytes: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.MediaUploadChunk(localipc.MediaUploadChunkParams{Workspace: dir, UploadID: begin.UploadID, Data: data}); err != nil {
		t.Fatal(err)
	}
	up, err := c.MediaUploadCommit(localipc.MediaUploadCommitParams{Workspace: dir, UploadID: begin.UploadID})
	if err != nil {
		t.Fatal(err)
	}
	first := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, VideoInput: true, MediaOutput: true,
		Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}, completed)
	drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue", VideoInput: true, MediaOutput: true}, completed)
	if d := c.trees[first.TreeID].state.rootEvidence().Drawing; d.Active || d.Dedicated.Model != "r/art" || requests.Load() != 2 {
		t.Fatal("video history did not suppress registered tool")
	}
}

func TestDrawingStepBudget(t *testing.T) {
	for _, limit := range []int32{1, 2} {
		var chats, images atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Stream bool }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("invalid request")
				return
			}
			if req.Stream {
				chats.Add(1)
				drawingReply(w, "call", false)
				return
			}
			images.Add(1)
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"image_generation_call","status":"completed","result":%q}]}`, base64.StdEncoding.EncodeToString([]byte(generationWebP)))
		}))
		t.Cleanup(server.Close)
		config, dir := t.TempDir(), t.TempDir()
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"r/art","provider":{"r":{"protocol":"openai-responses",
			"options":{"baseURL":%q},"models":{"art":{"imageOutput":true}}}},"chat":{"max_iterations":%d,"compaction":{"enabled":false}}}`, server.URL, limit))
		c := startTestCore(t, config, newTestListener(), nil, openNative)
		run := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, MediaOutput: true, Input: "draw"}, failed)
		if chats.Load() != 1 || images.Load() != limit-1 || len(c.trees[run.TreeID].state.generatedImages) != 0 {
			t.Fatal("generation exceeded step budget or published after failure", limit, chats.Load(), images.Load())
		}
	}
}

func TestDrawingNoFallback(t *testing.T) {
	for _, missingKey := range []bool{true, false} {
		var chats atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model  string
				Stream bool
				Tools  []struct{ Name string }
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Stream || req.Model != "self" {
				t.Error("unexpected dedicated or self-generation request")
				return
			}
			n := chats.Add(1)
			var drawing bool
			for _, tool := range req.Tools {
				drawing = drawing || tool.Name == "generate_image"
			}
			if drawing == missingKey {
				t.Error("tool discovery did not reflect dedicated credential")
			}
			if drawing && (n == 1 || n == 3) {
				drawingReply(w, fmt.Sprintf("call-%d", n), true)
			} else {
				drawingReply(w, "", false)
			}
		}))
		t.Cleanup(server.Close)
		config, dir := t.TempDir(), t.TempDir()
		key := "test-only"
		if missingKey {
			key = "{file:absent-drawing-key}"
		}
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"p/self","models":{"image":"r/art"},"provider":{
			"p":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"self":{"imageInput":true,"imageOutput":true}}},
			"r":{"protocol":"openai-responses","options":{"baseURL":%q,"apiKey":%q},"models":{"art":{"imageOutput":true}}}},
			"chat":{"compaction":{"enabled":false}}}`, server.URL, server.URL, key))
		c := startTestCore(t, config, newTestListener(), nil, openNative)
		up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}})
		if err != nil {
			t.Fatal(err)
		}
		first := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, Input: "edit", MediaOutput: true, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}, completed)
		if _, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "other tree", MediaOutput: true, Attachments: &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}}); err == nil {
			t.Fatal("another tree reused the bound attachment")
		}
		drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue", MediaOutput: true}, completed)
		if missingKey && chats.Load() != 2 || !missingKey && chats.Load() != 4 || len(c.trees[first.TreeID].state.generatedImages) != 0 {
			t.Fatal("drawing request sent without dedicated key or attachment rights", missingKey, chats.Load())
		}
	}
}
