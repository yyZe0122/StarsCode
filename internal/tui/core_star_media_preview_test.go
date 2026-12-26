package tui

import (
	"crypto/sha256"
	"fmt"
	"net"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func mediaCheckpoint(t *testing.T, peer net.Conn, in workflow.Input) {
	t.Helper()
	req := tuiRequest(t, peer, localipc.WorkflowGatePreview)
	p := req.Params.(localipc.CheckpointParams)
	if p.Workspace != "/乙" || p.Input == nil || *p.Input != in || p.GateID != "verify" || p.ApprovalID != "8" || p.TreeID != tuiTreeB || p.RunID != tuiRun1 {
		t.Fatal("wrong gate")
	}
	reply := localipc.CheckpointReply{Method: req.Method, TreeID: p.TreeID, RunID: p.RunID, GateID: p.GateID, ApprovalID: p.ApprovalID,
		Input: &in, Diff: &localipc.CheckpointPage{Kind: "unavailable", Entries: []localipc.CheckpointEntry{}}}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: reply}})
}

func mediaApproval(t *testing.T, mime string) (*coreModel, net.Conn, localipc.InteractionDetail, tea.Cmd) {
	t.Helper()
	m, main, w := controlFixture(t)
	m.motion.plain = true
	peer := mediaPipe(t, m)
	in := controlTestGate(w)
	g := w.snapshot.Items["graph"].Graph
	data := mediaPNG(t)
	in.Modality = "image"
	if mime == "image/webp" {
		data = []byte("RIFF\x04\x00\x00\x00WEBP")
	} else {
		if mime == "video/mp4" {
			in.Modality = "video"
		}
		in.NodeID = "s"
		g.Nodes[0].Outputs = nil
		w.snapshot.Items["node/n"].Node.Outputs = nil
		w.snapshot.Items["node/n"].Node.OutputAttemptNo = 0
		g.Edges[1].From = "s"
		g.TerminalIDs = []string{"n", "verify"}
	}
	in.SHA256, in.Bytes = fmt.Sprintf("%x", sha256.Sum256(data)), len(data)
	port := workflow.Port{PortID: in.OutputPort, TypeID: in.TypeID, Modality: in.Modality}
	for i, n := range g.Nodes {
		if n.NodeID == in.NodeID {
			g.Nodes[i].Outputs = []workflow.Port{port}
		}
	}
	g.Nodes[2].Inputs = []workflow.Port{port}
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	source := w.snapshot.Items["node/"+in.NodeID].Node
	source.OutputAttemptNo = 1
	source.Outputs = []workflow.Output{{PortID: in.OutputPort, Modality: in.Modality, TypeID: in.TypeID, Bytes: in.Bytes, SHA256: in.SHA256}}
	w.snapshot.Items["node/verify"].Node.Inputs = []workflow.Input{in}
	d := controlApproval()
	done := runConnectCmd(t, tuiPress(m, tea.KeyF6))
	controlDetail(t, main, w, d)
	m.Update(<-done)
	if m.stars.controls.panel.gate == nil {
		t.Fatal("missing gate", m.View().Content)
	}
	r := providerapi.MediaRef{WorkspaceKey: w.row.WorkspaceKey, TreeID: tuiTreeB, MediaID: tuiRun2, Bytes: len(data), MIME: mime, SHA256: in.SHA256}
	if r.IsVideo() {
		r.DurationMS = 4550
	}
	d.Media = []providerapi.MediaRef{r}
	done = runConnectCmd(t, tuiPress(m, 'm'))
	mediaHello(t, peer, "core", "media", "workflows")
	controlCheckGraph(t, peer, w)
	controlDetail(t, peer, w, d)
	if r.IsVideo() {
		q := tuiRequest(t, peer, localipc.MediaStat)
		if q.Params != (localipc.MediaStatParams{Workspace: w.row.Workspace, TreeID: tuiTreeB, MediaID: r.MediaID}) {
			t.Fatal("wrong video")
		}
		tuiSend(t, peer, localipc.Result{RequestID: q.RequestID, Value: localipc.MediaStatResult{WorkspaceKey: r.WorkspaceKey, TreeID: tuiTreeB, MediaID: r.MediaID,
			State: "bound", MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256, DurationMS: r.DurationMS}})
	} else {
		q := tuiRequest(t, peer, localipc.MediaRead)
		if q.Params != (localipc.MediaReadParams{Workspace: w.row.Workspace, TreeID: tuiTreeB, MediaID: r.MediaID, Length: r.Bytes}) {
			t.Fatal("wrong image")
		}
		tuiSend(t, peer, localipc.Result{RequestID: q.RequestID, Value: localipc.MediaReadResult{MediaID: r.MediaID, MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256, Data: data, NextOffset: len(data), EOF: true}})
	}
	mediaCheckpoint(t, peer, in)
	_, watch := m.Update(<-done)
	if watch == nil || m.stars.controls.panel.media == nil || m.client.Negotiated().Supports(localipc.GroupMedia) {
		t.Fatal("no isolated preview", m.View().Content)
	}
	return m, peer, d, watch
}

func TestStarMediaPreviewRevocationAndFreshAttempt(t *testing.T) {
	for _, change := range []string{"closed", "attempt", "permission", "project", "generation", "video"} {
		t.Run(change, func(t *testing.T) {
			mime := "image/png"
			if change == "video" {
				mime = "video/mp4"
			}
			m, peer, _, watch := mediaApproval(t, mime)
			p := m.stars.controls.panel
			if change == "video" {
				tuiViewContains(t, m, "视频元数据", "4.550 秒", "未预览内容", "不支持导出")
			} else {
				tuiViewContains(t, m, "灰度缩略图", "@@")
			}
			m.Update(tea.WindowSizeMsg{Width: 18, Height: 9})
			for _, line := range strings.Split(m.View().Content, "\n") {
				if strings.Contains(line, "\x1b") || ansi.StringWidth(line) > 18 {
					t.Fatal("unsafe preview", line)
				}
			}
			if tuiPress(m, 's') != nil || p.editor != nil || tuiPress(m, tea.KeyEnter) != nil || p.review != nil {
				t.Fatal("preview approved or exported seed")
			}
			switch change {
			case "permission":
				_ = peer.Close()
				m.Update(watch())
			case "attempt":
				p.gate.Inputs[0].AttemptNo++
				p.node("s").OutputAttemptNo++
				m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
			case "generation":
				m.gen++
				tuiPress(m, 's')
			case "project":
				p.watch.row.Workspace = "/新项目"
				tuiPress(m, 's')
			default:
				tuiPress(m, tea.KeyEscape)
			}
			if p.media != nil || strings.Contains(m.View().Content, "@@") || len(m.stars.controls.pending) != 0 {
				t.Fatal("stale preview or accidental write")
			}
		})
	}
}

func TestStarMediaGeneratedExport(t *testing.T) {
	for _, scenario := range []string{"export", "replaced", "lost", "late"} {
		t.Run(scenario, func(t *testing.T) {
			m, peer, d, _ := mediaApproval(t, "image/webp")
			p := m.stars.controls.panel
			tuiViewContains(t, m, "S 导出", "无法解码 WebP", "未预览内容")
			tuiPress(m, 's')
			m.Update(tea.PasteMsg{Content: "../outside.webp"})
			tuiPress(m, tea.KeyEnter)
			if p.review != nil || p.editor == nil {
				t.Fatal("accepted unsafe path")
			}
			m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
			m.Update(tea.PasteMsg{Content: "cover.webp"})
			tuiPress(m, tea.KeyEnter)
			tuiViewContains(t, m, "cover.webp", "不提交审批")
			done := runConnectCmd(t, controlConfirm(t, m))
			w := m.stars.watch
			controlCheckGraph(t, peer, w)
			if scenario == "replaced" {
				d.Media[0].MediaID = tuiTreeA
			}
			controlDetail(t, peer, w, d)
			if scenario != "replaced" {
				mediaCheckpoint(t, peer, p.gate.Inputs[0])
			}
			_, cmd := m.Update(<-done)
			if scenario == "replaced" {
				if cmd != nil || p.media != nil || p.review != nil {
					t.Fatal("accepted new ID for old digest")
				}
				return
			}
			done = runConnectCmd(t, cmd)
			req := tuiRequest(t, peer, localipc.MediaExport)
			if req.Params != (localipc.MediaExportParams{Workspace: "/乙", TreeID: tuiTreeB, MediaID: tuiRun2, RelativePath: "cover.webp"}) || tuiPress(m, tea.KeyEnter) != nil {
				t.Fatal("wrong export target")
			}
			r := d.Media[0]
			result := localipc.Result{RequestID: req.RequestID, Value: localipc.MediaExportResult{MediaID: r.MediaID, Bytes: r.Bytes, SHA256: r.SHA256}}
			if scenario == "lost" || scenario == "late" {
				if scenario == "late" {
					m.gen++
					tuiSend(t, peer, result)
				} else {
					_ = peer.Close()
				}
				m.Update(<-done)
				tuiPress(m, tea.KeyEscape)
				tuiPress(m, tea.KeyF6)
				q := m.stars.controls.panel.receipt
				if q == nil || q.media == nil || q.key().Method != req.Method || q.key().RequestID != req.RequestID || q.key().OriginInstance != tuiInstance || !strings.Contains(q.target, "cover.webp") {
					t.Fatal("lost exact export lock")
				}
				lookup := mediaPipe(t, m)
				done = runConnectCmd(t, tuiPress(m, 'r'))
				mediaHello(t, lookup, "core", "media")
				query := tuiRequest(t, lookup, localipc.GetCommandReceipt)
				if query.Params != q.key() {
					t.Fatal("changed original export")
				}
				receipt := localipc.CommandReceipt{State: "unknown"}
				if scenario == "late" {
					raw, err := localipc.EncodeFrame(result)
					if err != nil {
						t.Fatal(err)
					}
					receipt = localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}
				}
				tuiSend(t, lookup, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
				m.Update(<-done)
				if scenario == "lost" {
					if m.stars.controls.find(tuiTreeB) != q {
						t.Fatal("unknown receipt released export")
					}
					tuiPress(m, 'v')
					controlConfirm(t, m)
				}
			} else {
				tuiSend(t, peer, result)
				m.Update(<-done)
				if !strings.Contains(m.stars.note, "未提交审批") {
					t.Fatal(m.stars.note)
				}
			}
			if len(m.stars.controls.pending) != 0 || m.stars.watch != w || p.media != nil {
				t.Fatal("export altered gate")
			}
		})
	}
}
