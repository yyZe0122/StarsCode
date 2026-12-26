package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func toolsConfirm(t *testing.T, m *coreModel) tea.Cmd {
	t.Helper()
	if tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("unarmed Enter triggered an operation")
	}
	tuiPress(m, tea.KeyRight)
	return tuiPress(m, tea.KeyEnter)
}

func TestWorkbenchToolsMediaApprovalAndExpiry(t *testing.T) {
	// The main client can run workflows, but the new chat grant must not.
	w := openGraphWire(t, false, localipc.ModePersistent)
	m := w.m
	m.cfg.Workspace, m.cfg.ConfigDir = t.TempDir(), t.TempDir()
	m.Init()
	main := m.client
	peer := mediaPipe(t, m)
	img := mediaPNG(t)
	attach := func(name string, data []byte) {
		t.Helper()
		path := filepath.Join(m.cfg.Workspace, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		tuiPress(m, 'a')
		m.Update(tea.PasteMsg{Content: path})
		if tuiStep(t, m, tuiPress(m, tea.KeyEnter)) != nil {
			t.Fatal("selecting a local file initiated another operation")
		}
	}
	toolsPalette(t, m, "媒体")
	attach("first.png", img)
	attach("movie.mp4", []byte("0000ftypisom"))
	tuiViewContains(t, m, "不能混用")
	tuiPress(m, tea.KeyEscape)
	if !m.hasChatAttachments() || len(m.chatMediaDraft().files) != 1 || m.chatMedia.panel.media != nil {
		t.Fatal("mixed video and image or acquired media access before review")
	}
	f := m.chatMediaDraft().files[0]
	tuiPress(m, tea.KeyEscape)
	m.input.SetValue("describe this")
	checkTarget := func(w graphWire) {
		t.Helper()
		v := connectFixtureView("editable", "a")
		v.Main = "desk/one"
		w.result(localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
		v.Provider = &providerconfig.ProviderView{ID: "desk", Enabled: true, Driver: "codex"}
		req := w.result(localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
		if req.Params != (localipc.ConfigGetParams{ProviderID: "desk", ModelKey: "one"}) {
			t.Fatal("reviewed the wrong model")
		}
	}
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	checkTarget(w)
	if _, cmd := m.Update(<-done); cmd != nil || m.chatMedia.panel.page != "send" || m.chatMedia.panel.media != nil {
		t.Fatal("review bypassed media confirmation")
	}
	done = runConnectCmd(t, toolsConfirm(t, m))
	mediaHello(t, peer, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupMedia)
	checkTarget(graphWire{t: t, peer: peer})
	_, cmd := m.Update(<-done)
	batch := cmd().(tea.BatchMsg) // Connection watcher and original file re-read.
	if m.client != main || main.Negotiated().Supports(localipc.GroupMedia) || m.chatMedia.panel.media.Negotiated().Supports(localipc.GroupWorkflows) {
		t.Fatal("ordinary media access crossed the workflow boundary")
	}
	if _, err := m.chatMedia.panel.media.PrepareWorkflowMedia(localipc.MediaUploadParams{Workspace: m.cfg.Workspace, MIME: f.meta.MIME, Data: img}, f.meta); err == nil {
		t.Fatal("ordinary media connection permitted a workflow upload")
	}
	done = runConnectCmd(t, tuiStep(t, m, batch[1]))
	upload := tuiRequest(t, peer, localipc.MediaUpload)
	q := upload.Params.(localipc.MediaUploadParams)
	if q.Workspace != m.cfg.Workspace || q.TreeID != "" || !bytes.Equal(q.Data, img) || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("upload changed scope, content or ran twice")
	}
	meta := f.meta
	meta.MediaID = tuiChild
	tuiSend(t, peer, localipc.Result{RequestID: upload.RequestID, Value: meta})
	_, cmd = m.Update(<-done)
	done = runConnectCmd(t, cmd)
	stat := tuiRequest(t, peer, localipc.MediaStat)
	if stat.Params != (localipc.MediaStatParams{MediaID: tuiChild, Workspace: m.cfg.Workspace}) {
		t.Fatal("staged object not checked before sending")
	}
	tuiSend(t, peer, localipc.Error{RequestID: stat.RequestID, Code: localipc.CodeMediaNotFound})
	if _, next := m.Update(<-done); next != nil || !f.invalid || m.work != nil || len(m.agentControl.pending) != 0 {
		t.Fatal("expired upload continued to a turn")
	}
	tuiViewContains(t, m, "已过期")
	tuiPress(m, tea.KeyEscape)
	if tuiPress(m, tea.KeyEnter) != nil || m.input.Value() != "describe this" || m.work != nil || m.client != main {
		t.Fatal("expired attachment retried or silently fell back to text")
	}
}

func TestWorkbenchToolsMediaExportConflict(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{TreeID: tuiTreeA}, t.TempDir(), true)
	m := w.coreModel
	m.cfg.Workspace = t.TempDir()
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3)
	tuiReplyRoot(t, m, w.peer, m.Init(), root)
	tuiSubscribe(t, w.peer, tuiTreeA, 3, 3)
	peer := mediaPipe(t, m)
	toolsPalette(t, m, "image export")
	tuiPress(m, 'g')
	done := runConnectCmd(t, toolsConfirm(t, m))
	mediaHello(t, peer, localipc.GroupCore, localipc.GroupMedia)
	r := providerapi.MediaRef{TreeID: tuiTreeA, MediaID: tuiChild, WorkspaceKey: strings.Repeat("a", 64), SHA256: strings.Repeat("b", 64), Bytes: 12, MIME: "image/webp"}
	turn := tuiTurn(tuiRun1, 1, 3)
	turn.Input, turn.Media = nil, &r
	media := &tuiSelectionWire{coreModel: m, peer: peer}
	history := func(run string) {
		t.Helper()
		connectReply(t, media, localipc.RootView, localipc.RootViewResult{RootView: root})
		page := localipc.RootTurnsPage{TreeID: tuiTreeA, RunID: run, HeadSeq: 3, Turns: []localipc.ConversationTurn{turn}}
		req := connectReply(t, media, localipc.RootTurns, localipc.RootTurnsResult{RootTurns: page})
		if q := req.Params.(localipc.RootTurnsParams); q.TreeID != r.TreeID || q.RunID != run || !q.IncludeMedia || q.IncludeInput || q.Workspace != m.cfg.Workspace {
			t.Fatal("export looked up the wrong turn or read extra content")
		}
	}
	history("")
	m.Update(<-done)
	tuiPress(m, 's')
	for _, path := range []string{"../outside.webp", ".git/out.webp", ".starscode/out.webp", "out.png"} {
		m.Update(tea.PasteMsg{Content: path})
		if tuiPress(m, tea.KeyEnter) != nil || m.chatMedia.panel.page != "save" {
			t.Fatalf("accepted invalid destination %q", path)
		}
		tuiSelectionCtrl(m, 'u')
	}
	path := filepath.Join(m.cfg.Workspace, "existing.webp")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.PasteMsg{Content: "existing.webp"})
	tuiPress(m, tea.KeyEnter)
	done = runConnectCmd(t, toolsConfirm(t, m))
	history(tuiRun1)
	connectReply(t, media, localipc.MediaStat, localipc.MediaStatResult{WorkspaceKey: r.WorkspaceKey, TreeID: r.TreeID, MediaID: r.MediaID, State: "bound", MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256})
	_, cmd := m.Update(<-done)
	done = runConnectCmd(t, cmd)
	export := tuiRequest(t, peer, localipc.MediaExport)
	if export.Params != (localipc.MediaExportParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, MediaID: tuiChild, RelativePath: "existing.webp"}) {
		t.Fatal("export did not retain the reviewed target")
	}
	// Core owns the exclusive create. A conflict must return to path entry.
	tuiSend(t, peer, localipc.Error{RequestID: export.RequestID, Code: localipc.CodeExportConflict})
	if _, next := m.Update(<-done); next != nil || len(m.agentControl.pending) != 0 || m.chatMedia.panel.page != "save" {
		t.Fatal("export conflict retried or reported success")
	}
	tuiViewContains(t, m, "文件已存在")
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatal("TUI replaced the destination after a conflict")
	}
}
