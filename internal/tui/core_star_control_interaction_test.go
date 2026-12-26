package tui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func controlRoot(t *testing.T, peer net.Conn, w *starsWatch, item *localipc.Pending) {
	t.Helper()
	req := tuiRequest(t, peer, localipc.RootView)
	if req.Params != (localipc.RootViewParams{Workspace: w.row.Workspace, TreeID: tuiTreeB}) {
		t.Fatal("read Agent instead of selected tree", req.Params)
	}
	root := tuiRoot(tuiTreeB, tuiRun1, "running", "", 1, 10)
	root.TreeKind = localipc.TreeKindWorkflow
	root.TreeState = append(root.TreeState, localipc.TreeNode{TaskID: tuiChild, ParentTaskID: tuiTreeB, State: "running"})
	if item != nil {
		root.TreeState[0].State = "waiting"
		root.Pending = []localipc.Pending{*item}
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootViewResult{RootView: root}})
}

func controlDetail(t *testing.T, peer net.Conn, w *starsWatch, d localipc.InteractionDetail) {
	t.Helper()
	item := localipc.Pending{TaskID: d.TaskID, Kind: d.Kind, ID: d.ID}
	controlRoot(t, peer, w, &item)
	req := tuiRequest(t, peer, localipc.GetInteraction)
	raw, err := json.Marshal(req.Params)
	var got localipc.InteractionParams
	if err != nil || json.Unmarshal(raw, &got) != nil || got != d.InteractionParams {
		t.Fatal("interaction mismatch", req.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.InteractionResult{Interaction: d}})
}

func controlApproval() localipc.InteractionDetail {
	return localipc.InteractionDetail{InteractionParams: localipc.InteractionParams{TreeID: tuiTreeB, TaskID: tuiTreeB, ID: "8", Kind: localipc.ApprovalKind},
		Lineage: []localipc.LineageEntry{{TaskID: tuiTreeB, AdmissionSeq: 1}}, RunID: tuiRun1, Effects: new(uint8), Summary: "严格验收 · 版本 #6 · 1 项有待验证"}
}

func TestStarControlQuestionGroup(t *testing.T) {
	m, peer, w := controlFixture(t)
	d := controlApproval()
	d.Kind, d.Summary, d.Effects = localipc.QuestionKind, "", nil
	d.Questions = []localipc.InteractionQuestion{
		{Key: "8.1", Question: "Select", ChoiceOnly: true, Options: []string{"yes", "no"}},
		{Key: "8.2", Question: "Explain"},
	}
	done := runConnectCmd(t, tuiPress(m, tea.KeyF6))
	controlDetail(t, peer, w, d)
	m.Update(<-done)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "because"})
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "yes", "because")
	done = runConnectCmd(t, controlConfirm(t, m))
	controlDetail(t, peer, w, d)
	controlCheckGraph(t, peer, w)
	_, cmd := m.Update(<-done)
	done = runConnectCmd(t, cmd)
	req := tuiRequest(t, peer, "answer_question")
	raw, err := json.Marshal(req.Params)
	var got localipc.QuestionParams
	if err != nil || json.Unmarshal(raw, &got) != nil || got.TreeID != tuiTreeB || got.TaskID != tuiTreeB || got.QuestionID != "8" ||
		!slices.Equal(got.Answers, []localipc.QuestionAnswer{{Key: "8.1", Answer: "yes"}, {Key: "8.2", Answer: "because"}}) {
		t.Fatal("wrong group", req.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	m.Update(<-done)
	if m.input.Value() != "Agent draft" || len(m.stars.controls.pending) != 0 {
		t.Fatal("answer not isolated")
	}
}

func controlCheckGraph(t *testing.T, peer net.Conn, w *starsWatch) {
	t.Helper()
	page := localipc.WorkflowPage{TreeID: tuiTreeB, HeadSeq: 10, StateSeq: w.snapshot.StateSeq}
	for _, v := range w.snapshot.Items {
		page.Items = append(page.Items, v)
	}
	slices.SortFunc(page.Items, func(a, b localipc.WorkflowItem) int { return strings.Compare(a.Key, b.Key) })
	starsTestSnapshot(t, peer, localipc.WorkflowViewParams{Workspace: w.row.Workspace, TreeID: tuiTreeB}, page)
}

func TestStarControlStrictAcceptanceAndCrossClientAnswer(t *testing.T) {
	for _, scenario := range []string{"accepted", "answered elsewhere", "supplement", "changed evidence", "revoked", "pending changed on submit"} {
		t.Run(scenario, func(t *testing.T) {
			m, peer, w := controlFixture(t)
			state := w.snapshot.Items["state"].State
			state.StrictAcceptance, state.InFlight = true, ""
			m.root.Pending = []localipc.Pending{{TaskID: tuiTreeA, ID: "8", Kind: localipc.ApprovalKind}}
			other := m.root.Pending[0]
			detail := controlApproval()
			done := runConnectCmd(t, tuiPress(m, tea.KeyF6))
			controlDetail(t, peer, w, detail)
			m.Update(<-done)
			tuiViewContains(t, m, "严格验收", "保持原样", tuiTreeB)
			tuiPress(m, tea.KeyUp)
			tuiPress(m, tea.KeyEnter)
			if scenario == "supplement" || scenario == "revoked" {
				if scenario == "supplement" {
					w.snapshot.StateSeq = 9
					state.RequirementsSeq = 9
				} else {
					m.client, _ = tuiInteractionClient(t, m.ctx)
				}
				if controlConfirm(t, m) != nil || len(m.stars.controls.pending) != 0 || strings.Contains(m.View().Content, "1 项有待验证") {
					t.Fatal("stale evidence survived")
				}
				return
			}
			done = runConnectCmd(t, controlConfirm(t, m))
			if scenario == "answered elsewhere" {
				controlRoot(t, peer, w, nil)
			} else {
				if scenario == "changed evidence" {
					detail.Summary = "验收内容已失效"
				}
				controlDetail(t, peer, w, detail)
				if scenario != "changed evidence" {
					controlCheckGraph(t, peer, w)
				}
			}
			_, cmd := m.Update(<-done)
			if scenario == "answered elsewhere" || scenario == "changed evidence" {
				if cmd != nil || len(m.stars.controls.pending) != 0 || m.stars.controls.panel.card != nil {
					t.Fatal("stale answer submitted")
				}
				return
			}
			done = runConnectCmd(t, cmd)
			req := tuiRequest(t, peer, "answer_approval")
			if req.Params != (localipc.ApprovalParams{TreeID: tuiTreeB, TaskID: tuiTreeB, ApprovalID: "8", Decision: string(driver.Allow)}) {
				t.Fatal("cross-tree answer", req.Params)
			}
			if scenario == "accepted" {
				tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			} else {
				tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeInteractionNotPending})
			}
			m.Update(<-done)
			if m.root.Pending[0] != other || state.Acceptance != nil || state.Completed || m.stars.watch != w {
				t.Fatal("invented success or broke Agent follow")
			}
			if scenario != "accepted" && !strings.Contains(m.stars.note, "未生效") {
				t.Fatal("treated conflict as own success", m.stars.note)
			}
		})
	}
}

func controlTestGate(w *starsWatch) workflow.Input {
	g := w.snapshot.Items["graph"].Graph
	port := workflow.Port{PortID: "text", TypeID: "article", Modality: "text"}
	g.Nodes[0].Outputs = []workflow.Port{port}
	g.Nodes = append(g.Nodes, workflow.Node{NodeID: "verify", Kind: workflow.HumanGate, Required: new(true), Inputs: []workflow.Port{port}})
	g.Edges = append(g.Edges, workflow.Edge{EdgeID: "proof", Kind: workflow.Artifact, From: "n", To: "verify", InputPort: "text", OutputPort: "text"})
	g.TerminalIDs = []string{"verify"}
	w.snapshot.StateSeq = 8
	w.snapshot.Items["state"].State.InFlight = "verify"
	w.snapshot.Items["edge/proof"] = localipc.WorkflowItem{Key: "edge/proof", Edge: &localipc.WorkflowEdge{EdgeID: "proof", Traversed: true}}
	n := w.snapshot.Items["node/n"].Node
	n.OutputAttemptNo, n.Status, n.Valid = 1, workflow.NodeCompleted, true
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("body")))
	n.Outputs = []workflow.Output{{PortID: "text", TypeID: "article", Modality: "text", Bytes: 4, SHA256: sum}}
	in := workflow.Input{NodeID: "n", InputPort: "text", OutputPort: "text", TypeID: "article", Modality: "text", AttemptNo: 1, Bytes: 4, SHA256: sum}
	gate := &localipc.WorkflowNode{NodeID: "verify", RunID: tuiRun1, TaskID: tuiTreeB, AdmissionSeq: 1, Status: workflow.NodeWaiting, InteractionID: "8", Inputs: []workflow.Input{in}}
	w.snapshot.Items["node/verify"] = localipc.WorkflowItem{Key: "node/verify", Node: gate}
	w.focus = 2
	return in
}

func TestStarControlGateEvidenceAndFeedback(t *testing.T) {
	m, peer, w := controlFixture(t)
	in := controlTestGate(w)
	detail := controlApproval()
	detail.Summary = "Review the result"
	done := runConnectCmd(t, tuiPress(m, tea.KeyF6))
	controlDetail(t, peer, w, detail)
	m.Update(<-done)
	tuiViewContains(t, m, "人工门 verify", in.SHA256)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	if p := m.stars.controls.panel; p.review.params.(localipc.CheckpointParams).Decision != driver.Deny {
		t.Fatal("down must reject as on the Agent card")
	}
	tuiPress(m, tea.KeyEscape)
	done = runConnectCmd(t, tuiPress(m, 'p'))
	req := tuiRequest(t, peer, localipc.WorkflowGatePreview)
	params := req.Params.(localipc.CheckpointParams)
	if params.Input == nil || *params.Input != in || params.GateID != "verify" || params.ApprovalID != "8" {
		t.Fatal("wrong input")
	}
	reply := localipc.CheckpointReply{Method: req.Method, TreeID: tuiTreeB, RunID: tuiRun1, GateID: "verify", ApprovalID: "8", Input: &in, Text: new("body"),
		Diff: &localipc.CheckpointPage{Kind: "unavailable", Entries: []localipc.CheckpointEntry{}}}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: reply}})
	m.Update(<-done)
	tuiViewContains(t, m, "body", "生产尝试 1")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'e')
	m.Update(tea.PasteMsg{Content: "请核对边界"})
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "拒绝时附此意见", "请核对边界")
	tuiPress(m, tea.KeyEnter)
	done = runConnectCmd(t, controlConfirm(t, m))
	controlDetail(t, peer, w, detail)
	controlCheckGraph(t, peer, w)
	_, cmd := m.Update(<-done)
	done = runConnectCmd(t, cmd)
	req = tuiRequest(t, peer, localipc.WorkflowGateAnswer)
	if req.Params != (localipc.CheckpointParams{Workspace: "/乙", TreeID: tuiTreeB, RunID: tuiRun1, GateID: "verify", ApprovalID: "8", Decision: driver.Deny, Feedback: "请核对边界"}) {
		t.Fatal("missing feedback", req.Params)
	}
	reply = localipc.CheckpointReply{Method: req.Method, TreeID: tuiTreeB, RunID: tuiRun1, GateID: "verify", ApprovalID: "8"}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: reply}})
	m.Update(<-done)
	if m.stars.controls.find(tuiTreeB) != nil || w.focus != 2 {
		t.Fatal("gate receipt lost")
	}
}

func TestStarControlGateRejectsNewVersionAndPath(t *testing.T) {
	for _, kind := range []string{"attempt", "lineage", "pending", "project"} {
		t.Run(kind, func(t *testing.T) {
			m, peer, w := controlFixture(t)
			controlTestGate(w)
			d := controlApproval()
			switch kind {
			case "attempt":
				w.snapshot.Items["node/n"].Node.OutputAttemptNo = 2
			case "lineage":
				d.Lineage[0].AdmissionSeq = 2
			case "pending":
				d.ID = "9"
			}
			done := runConnectCmd(t, tuiPress(m, tea.KeyF6))
			if kind == "pending" {
				controlRoot(t, peer, w, &localipc.Pending{TaskID: d.TaskID, ID: d.ID, Kind: d.Kind})
			} else {
				controlDetail(t, peer, w, d)
			}
			msg := <-done
			if kind == "project" {
				w.row.Workspace = "/新目录"
			}
			m.Update(msg)
			if p := m.stars.controls.panel; p.card != nil || p.gate != nil {
				t.Fatal("accepted mismatched evidence")
			}
		})
	}
}

func TestStarControlCancelScope(t *testing.T) {
	for _, method := range []string{localipc.CancelTask, "cancel_run"} {
		t.Run(method, func(t *testing.T) {
			m, peer, w := controlFixture(t)
			tuiPress(m, 'm')
			tuiPress(m, tea.KeyEnd)
			if method == localipc.CancelTask {
				tuiPress(m, tea.KeyUp)
			}
			tuiPress(m, tea.KeyEnter)
			done := runConnectCmd(t, controlConfirm(t, m))
			controlRoot(t, peer, w, nil)
			controlCheckGraph(t, peer, w)
			_, cmd := m.Update(<-done)
			done = runConnectCmd(t, cmd)
			req := tuiRequest(t, peer, method)
			if method == localipc.CancelTask {
				if req.Params != (localipc.CancelTaskParams{Workspace: "/乙", TreeID: tuiTreeB, RunID: tuiRun1, TaskID: tuiChild, AdmissionSeq: 3}) {
					t.Fatal(req.Params)
				}
			} else if req.Params != (localipc.RunParams{TreeID: tuiTreeB, RunID: tuiRun1}) {
				t.Fatal(req.Params)
			}
			tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			m.Update(<-done)
			if w.snapshot.Items["state"].State.Terminated || w.snapshot.Items["node/n"].Node.CancelRequested {
				t.Fatal("fabricated cancellation")
			}
		})
	}
}
