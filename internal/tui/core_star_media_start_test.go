package tui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func mediaPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 4, 2))
	copy(img.Pix, []byte{0, 0, 255, 255, 255, 255, 0, 0})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func mediaPipe(t *testing.T, m *coreModel) net.Conn {
	t.Helper()
	conn, peer := tuiPipe(t, m.ctx)
	used := false
	m.cfg.Redial = func(context.Context) (net.Conn, error) {
		if used {
			t.Error("unexpected media reconnect")
			return nil, net.ErrClosed
		}
		used = true
		return conn, nil
	}
	return peer
}

func mediaHello(t *testing.T, peer net.Conn, groups ...string) {
	t.Helper()
	slices.Sort(groups)
	h := tuiRead(t, peer).(localipc.Hello)
	if !slices.Equal(h.Capabilities, groups) {
		t.Fatal("unexpected grants", h.Capabilities)
	}
	tuiSend(t, peer, localipc.HelloAck{Major: h.Major, Minor: h.Minor, Mode: localipc.ModePersistent, Capabilities: groups, InstanceID: tuiInstance})
}

func mediaChain(t *testing.T, modality string) (chainWire, *chainBatch, net.Conn) {
	t.Helper()
	w := openChainWire(t, localipc.ModePersistent)
	p := w.panel
	b := chainFixture(t, chainPresets[0], p.dir, "review")
	g := b.graph.Workflow
	port := workflow.Port{PortID: "source", TypeID: "proof", Modality: modality}
	if modality != "" {
		g.Nodes[0].Outputs = append(g.Nodes[0].Outputs, port)
		g.Nodes[1].Inputs = append(g.Nodes[1].Inputs, port)
		g.Edges = append(g.Edges, workflow.Edge{Kind: workflow.Artifact, EdgeID: "source", From: "coordinator", To: "findings", InputPort: "source", OutputPort: "source"})
	} else {
		port.Modality = agentprofile.Image
		g.Nodes[1].Outputs = []workflow.Port{port}
	}
	b.graph = graphPhysical(t, g, b.graph.Scope)
	p.show("prepare")
	p.selection = -1
	p.useDraft(b.graph, map[string]string{"coordinator": localipc.WorkflowPreferReadOnly, "findings": localipc.WorkflowPreferReadOnly})
	w.key('t')
	w.m.starsPaste("check evidence")
	w.key(tea.KeyEnter)
	peer := mediaPipe(t, w.m)
	if modality != "" {
		path, data := filepath.Join(t.TempDir(), "narrow 屏.png"), mediaPNG(t)
		if modality == agentprofile.Video {
			path = filepath.Join(t.TempDir(), "input.mp4")
			data = append([]byte("\x00\x00\x00\x18ftypmp42"), make([]byte, localipc.MaxMediaUploadChunkBytes)...)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			w.key('a')
			w.m.starsPaste(path)
			w.receive(runConnectCmd(t, w.key(tea.KeyEnter)))
			if p.draft.seed.path != path || p.draft.seed.port != port || len(p.launches) != 0 {
				t.Fatal("selection uploaded or bound to wrong port", p.note)
			}
			if i == 0 {
				w.key('x')
				if p.draft.seed.path != "" || w.key(tea.KeyEnter) != nil || p.page != "prepare" {
					t.Fatal("removed seed remained usable")
				}
			}
		}
	}
	done := runConnectCmd(t, w.key('r'))
	w.result(localipc.WorkflowPreflight, chainReport(b, false))
	w.receive(done)
	if w.key(tea.KeyEnter) != nil || p.page != "confirm" || w.key(tea.KeyEnter) != nil {
		t.Fatal("unarmed start", p.note)
	}
	rows, _ := p.startLines()
	if modality != "" && !strings.Contains(strings.Join(rows, "\n"), "接收行星") {
		t.Fatal("missing recipients")
	}
	w.key(tea.KeyRight)
	if p.key(w.m, tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}) != nil {
		t.Fatal("repeat started")
	}
	return w, b, peer
}

func mediaConfirm(t *testing.T, w chainWire, b *chainBatch, peer net.Conn) tea.Cmd {
	t.Helper()
	done := runConnectCmd(t, w.key(tea.KeyEnter))
	mediaHello(t, peer, "workflows", "media", "profiles")
	req := tuiRequest(t, peer, localipc.WorkflowPreflight)
	if !reflect.DeepEqual(req.Params, chainPreflightParams(w.panel.reviewed)) {
		t.Fatal("different preflight", req.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: chainReport(b, false)})
	return w.receive(done)
}

func TestStarMediaStartFromPrepare(t *testing.T) {
	for _, modality := range []string{agentprofile.Image, agentprofile.Video, ""} {
		t.Run("seed-"+modality, func(t *testing.T) {
			w, b, peer := mediaChain(t, modality)
			main := w.m.client
			cmd := mediaConfirm(t, w, b, peer)
			seed := w.panel.draft.seed
			data, _ := seed.read()
			meta := seed.meta
			meta.MediaID = tuiChild
			seen := make(map[string]bool)
			step := func(method string, reply any) any {
				t.Helper()
				done := runConnectCmd(t, cmd)
				req := tuiRequest(t, peer, method)
				if seen[req.RequestID] || w.key(tea.KeyEnter) != nil {
					t.Fatal("duplicate command")
				}
				seen[req.RequestID] = true
				tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: reply})
				cmd = w.receive(done)
				return req.Params
			}
			ws := w.panel.dir.path
			switch modality {
			case agentprofile.Image:
				got := step(localipc.MediaUpload, meta).(localipc.MediaUploadParams)
				if got.Workspace != ws || got.TreeID != "" || got.MIME != meta.MIME || !bytes.Equal(got.Data, data) {
					t.Fatal("wrong image")
				}
			case agentprofile.Video:
				got := step(localipc.MediaUploadBegin, localipc.MediaUploadBeginResult{UploadID: tuiRun2}).(localipc.MediaUploadBeginParams)
				if got != (localipc.MediaUploadBeginParams{Workspace: ws, MIME: meta.MIME, Bytes: len(data), SHA256: meta.SHA256}) {
					t.Fatal("wrong video declaration")
				}
				for i := 0; i < len(data); i += localipc.MaxMediaUploadChunkBytes {
					end := min(i+localipc.MaxMediaUploadChunkBytes, len(data))
					chunk := step(localipc.MediaUploadChunk, localipc.MediaUploadChunkResult{NextOffset: end}).(localipc.MediaUploadChunkParams)
					if chunk.Offset != i || chunk.UploadID != tuiRun2 || chunk.Workspace != ws || chunk.TreeID != "" || chunk.MIME != "" || !bytes.Equal(chunk.Data, data[i:end]) {
						t.Fatal("bad chunk")
					}
				}
				commit := step(localipc.MediaUploadCommit, localipc.MediaUploadCommitResult{MediaID: tuiChild, MIME: meta.MIME, Bytes: meta.Bytes, SHA256: meta.SHA256, DurationMS: 1200})
				if commit != (localipc.MediaUploadCommitParams{Workspace: ws, UploadID: tuiRun2}) {
					t.Fatal("wrong commit")
				}
			}
			params := step(localipc.WorkflowStart, localipc.StartTurnResult{TreeID: tuiTreeB, RunID: tuiRun1}).(localipc.WorkflowStartParams)
			if params.Workspace != ws || params.Ref != chainRef(b.graph) || params.AcceptedPermissionDigest != w.panel.report.PermissionPlan.Digest ||
				(modality == "") != (params.SeedAttachment == nil) || modality != "" && *params.SeedAttachment != (localipc.SeedAttachment{MediaID: tuiChild, PortID: "source"}) {
				t.Fatal("wrong seed or target")
			}
			if cmd == nil || w.m.stars.watch.row.TreeID != tuiTreeB || w.m.input.Value() != "普通 Agent 草稿" || main != w.m.client || main.Negotiated().Supports(localipc.GroupMedia) {
				t.Fatal("main connection changed or follow missing")
			}
			done := runConnectCmd(t, cmd)
			read := tuiRequest(t, w.peer, localipc.WorkflowView)
			tuiSend(t, w.peer, localipc.Error{RequestID: read.RequestID, Code: localipc.CodeNotFound})
			w.m.Update(<-done)
		})
	}
}

func TestStarMediaSeedChangesAndBounds(t *testing.T) {
	w, b, peer := mediaChain(t, agentprofile.Image)
	s := w.panel.draft.seed
	changed := mediaPNG(t)
	changed[len(changed)-1] ^= 1
	if err := os.WriteFile(s.path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if mediaConfirm(t, w, b, peer) != nil || len(w.panel.launches) != 0 || !w.panel.blocked() {
		t.Fatal("changed seed uploaded")
	}
	if _, _, err := readStarSeed(s.path, workflow.Port{Modality: agentprofile.Video}); err == nil {
		t.Fatal("wrong modality")
	}
	large := append(mediaPNG(t), make([]byte, providerapi.MaxImageBytes)...)
	if err := os.WriteFile(s.path, large, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readStarSeed(s.path, s.port); err == nil {
		t.Fatal("oversize image")
	}
	w.key('a')
	w.m.starsPaste(s.path)
	if w.receive(runConnectCmd(t, w.key(tea.KeyEnter))) != nil || w.panel.draft.seed.path != "" {
		t.Fatal("failed replacement left old selection active")
	}
	w.m.cfg.Redial = nil
	if w.panel.mediaIssue(w.m) == "" || w.key('a') != nil || w.panel.editor != nil {
		t.Fatal("missing redial")
	}
}

func TestStarMediaPlanChangedBeforeUpload(t *testing.T) {
	w, b, peer := mediaChain(t, agentprofile.Image)
	done := runConnectCmd(t, w.key(tea.KeyEnter))
	mediaHello(t, peer, "workflows", "media", "profiles")
	r := tuiRequest(t, peer, localipc.WorkflowPreflight)
	report := chainReport(b, false)
	report.PermissionPlan.Digest = strings.Repeat("c", 64)
	tuiSend(t, peer, localipc.Result{RequestID: r.RequestID, Value: report})
	if w.receive(done) != nil || len(w.panel.launches) != 0 || !w.panel.blocked() || w.panel.page != "prepare" {
		t.Fatal("changed plan permitted upload or start")
	}
}

func TestStarMediaUploadUnknownAndLateReply(t *testing.T) {
	for _, late := range []bool{false, true} {
		w, b, peer := mediaChain(t, agentprofile.Image)
		cmd := mediaConfirm(t, w, b, peer)
		done := runConnectCmd(t, cmd)
		r := tuiRequest(t, peer, localipc.MediaUpload)
		meta := w.panel.draft.seed.meta
		meta.MediaID = tuiChild
		result := localipc.Result{RequestID: r.RequestID, Value: meta}
		if late {
			w.m.closeStars()
			tuiSend(t, peer, result)
		} else {
			_ = peer.Close()
		}
		if w.receive(done) != nil || len(w.panel.launches) != 1 || w.panel.launches[0].attempt != nil {
			t.Fatal("unknown or abandoned upload continued")
		}
		if !late {
			w.m.closeStars()
		}
		w.m.stars.open = true
		w.m.openChain(nil)
		lock := w.panel.launches[0].write
		if lock.key().RequestID != r.RequestID || w.m.stars.chains.panel.page != "receipt" {
			t.Fatal("lost upload lock")
		}
		lookup := mediaPipe(t, w.m)
		done = runConnectCmd(t, w.key('r'))
		mediaHello(t, lookup, "core", "media")
		q := tuiRequest(t, lookup, localipc.GetCommandReceipt)
		if q.Params != lock.key() {
			t.Fatal("misdirected recovery")
		}
		raw, err := localipc.EncodeFrame(result)
		if err != nil {
			t.Fatal(err)
		}
		tuiSend(t, lookup, localipc.Result{RequestID: q.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
		if w.receive(done) != nil || len(w.panel.launches) != 0 {
			t.Fatal("receipt replayed or resumed launch")
		}
	}
}

func TestStarMediaStartUnknownAfterUpload(t *testing.T) {
	w, b, peer := mediaChain(t, agentprofile.Image)
	done := runConnectCmd(t, mediaConfirm(t, w, b, peer))
	upload := tuiRequest(t, peer, localipc.MediaUpload)
	meta := w.panel.draft.seed.meta
	meta.MediaID = tuiChild
	tuiSend(t, peer, localipc.Result{RequestID: upload.RequestID, Value: meta})
	done = runConnectCmd(t, w.receive(done))
	start := tuiRequest(t, peer, localipc.WorkflowStart)
	_ = peer.Close()
	if w.receive(done) != nil || len(w.panel.launches) != 1 || w.key(tea.KeyEnter) != nil {
		t.Fatal("unknown start was retired or replayed")
	}
	l := w.panel.launches[0]
	key := l.write.key()
	if !strings.Contains(l.write.step, meta.MediaID) || key != (localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, Method: localipc.WorkflowStart, RequestID: start.RequestID}) {
		t.Fatal("lost original start", key)
	}
	main := w.m.client
	reopen := func() {
		w.m.stars.open, w.m.stars.client = true, w.m.client
		if w.m.openChain(nil) != nil || w.m.stars.chains.panel.page != "receipt" {
			t.Fatal("lost launch lock")
		}
	}
	w.m.closeStars()
	w.m.client, _ = starsTestClient(t, w.m.ctx, tuiRestarted)
	reopen()
	if w.receive(runConnectCmd(t, w.key('r'))) != nil || l.write == nil || l.write.key() != key {
		t.Fatal("changed profile access retired start")
	}
	w.m.closeStars()
	w.m.client = main
	reopen()
	lookup := mediaPipe(t, w.m)
	done = runConnectCmd(t, w.key('r'))
	mediaHello(t, lookup, "core", "media", "profiles", "workflows")
	q := tuiRequest(t, lookup, localipc.GetCommandReceipt)
	if q.Params != key {
		t.Fatal("wrong start lookup")
	}
	result := localipc.StartTurnResult{TreeID: tuiTreeB, RunID: tuiRun1}
	raw, err := localipc.EncodeFrame(localipc.Result{RequestID: key.RequestID, Value: result})
	if err != nil {
		t.Fatal(err)
	}
	tuiSend(t, lookup, localipc.Result{RequestID: q.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
	if w.receive(done) != nil || l.started != result || l.write != nil || l.attempt != nil || w.m.stars.watch != nil {
		t.Fatal("receipt started another task or lost the original")
	}
}
