package tui

import (
	"net"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type graphWire struct {
	t    *testing.T
	m    *coreModel
	p    *starGraph
	peer net.Conn
}

func openGraphWire(t *testing.T, basic bool, mode localipc.Mode) graphWire {
	t.Helper()
	ctx := tuiTestContext(t)
	conn, peer := tuiPipe(t, ctx)
	caps := []string{localipc.GroupCore, localipc.GroupProfiles, localipc.GroupWorkflows}
	ready := make(chan *coreclient.Client, 1)
	go func() {
		client, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: caps}, nil)
		if err != nil {
			t.Error(err)
		}
		ready <- client
	}()
	tuiRead(t, peer)
	tuiSend(t, peer, localipc.HelloAck{Mode: mode, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: tuiInstance})
	c := <-ready
	if c == nil {
		t.Fatal("missing client")
	}
	cfg := tuiConfig(t, c, CoreTarget{}, nil)
	cfg.Persistent = mode == localipc.ModePersistent
	m := tuiTestModel(t, ctx, cfg)
	m.motion.plain = true
	return graphWire{t: t, m: m, p: newStarGraph(m, cfg.Workspace, driver.GlobalScope, nil, basic), peer: peer}
}

func (w graphWire) press(keys ...string) tea.Cmd {
	w.t.Helper()
	var cmd tea.Cmd
	for _, key := range keys {
		if cmd != nil {
			w.t.Fatal("unhandled asynchronous command")
		}
		code := map[string]rune{"up": tea.KeyUp, "down": tea.KeyDown, "right": tea.KeyRight, "left": tea.KeyLeft, "esc": tea.KeyEsc,
			"enter": tea.KeyEnter, "delete": tea.KeyDelete, "home": tea.KeyHome, "end": tea.KeyEnd, "pgdown": tea.KeyPgDown, "f5": tea.KeyF5}[key]
		msg := tea.KeyPressMsg{Code: code}
		if strings.HasPrefix(key, "ctrl+") {
			msg = tea.KeyPressMsg{Code: rune(key[5]), Mod: tea.ModCtrl}
		} else if code == 0 {
			msg = tea.KeyPressMsg{Code: rune(key[0]), Text: key}
		}
		cmd = w.p.key(w.m, msg)
	}
	return cmd
}

func (w graphWire) replace(value string) {
	w.t.Helper()
	w.press("enter", "ctrl+u")
	w.p.paste(w.m, value)
	w.press("enter")
}

func (w graphWire) finish(done <-chan tea.Msg) tea.Cmd {
	w.t.Helper()
	select {
	case msg := <-done:
		cmd, handled := w.p.update(w.m, msg)
		if !handled {
			w.t.Fatal("lost panel message")
		}
		return cmd
	case <-w.m.ctx.Done():
		w.t.Fatal("timed out waiting for graph command")
	}
	return nil
}

func (w graphWire) result(method string, v any) localipc.Request {
	w.t.Helper()
	req := tuiRequest(w.t, w.peer, method)
	tuiSend(w.t, w.peer, localipc.Result{RequestID: req.RequestID, Value: v})
	return req
}

func (w graphWire) pin() {
	for i := range w.p.graph.Nodes {
		n := &w.p.graph.Nodes[i]
		if n.Kind != workflow.HumanGate {
			n.ProfileRef = &driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: n.NodeID, Revision: tuiTreeA + tuiTreeA}
		}
	}
}

func TestStarGraphKeyboardDraftAndUndo(t *testing.T) {
	w := openGraphWire(t, false, localipc.ModePersistent)
	p := w.p
	w.press("+", "ctrl+s", "+", "ctrl+s", "t", "home", "l", "ctrl+s")
	w.pin()
	if err := p.graph.Validate(); err != nil {
		t.Fatalf("blank to basic: %v", err)
	}
	w.press("g")
	w.replace("审查")
	w.press("down")
	w.replace("我的/星链")
	w.press("end")
	w.press("up")
	w.replace("1025")
	w.press("ctrl+s")
	if p.form == nil || p.graph.DisplayName == "审查" {
		t.Fatal("invalid budget partially committed")
	}
	w.replace("345")
	w.press("ctrl+s")
	if p.graph.WorkflowID != "我的/星链" || p.graph.Limits.MaxTotalAttempts != 345 {
		t.Fatal("settings not applied")
	}
	w.press("home", "down", "e")
	w.replace("报告")
	w.press("end", "up", "up")
	w.replace("-32")
	w.press("down")
	w.replace("49")
	w.press("ctrl+s")
	n := p.graph.Nodes[1]
	if n.NodeID != "报告" || *n.Layout != (workflow.Layout{X: -32, Y: 49}) || p.graph.TerminalIDs[0] != "报告" || p.graph.Edges[1].To != "报告" {
		t.Fatal("node edit did not preserve its references")
	}
	w.press("p", "enter")
	w.replace("摘要")
	w.press("ctrl+s")
	if p.graph.Edges[1].InputPort != "摘要" {
		t.Fatal("port rename broke its producer")
	}
	w.press("ctrl+z")
	if p.graph.Edges[1].InputPort != "task_summary" {
		t.Fatal("port undo lost the original connection")
	}
	w.press("p", "delete", "enter")
	if len(p.graph.Nodes[1].Inputs) != 1 {
		t.Fatal("unarmed deletion succeeded")
	}
	w.press("right", "enter")
	if len(p.graph.Nodes[1].Inputs) != 0 || len(p.graph.Edges) != 1 {
		t.Fatal("connected port removal left a dangling edge")
	}
	w.press("ctrl+z", "t", "ctrl+z")
	if err := p.graph.Validate(); err != nil {
		t.Fatal(err)
	}
	w.press("+", "right", "ctrl+s")
	if p.graph.Nodes[2].Kind != workflow.HumanGate {
		t.Fatal("failed to add human gate")
	}
	w.press("t", "up", "t", "l", "ctrl+s")
	if err := p.graph.Validate(); err != nil {
		t.Fatalf("gate ordering: %v", err)
	}
	w.press("home", "down", "down", "l", "right", "right", "ctrl+s")
	if p.graph.Edges[len(p.graph.Edges)-1].Kind != workflow.Rework {
		t.Fatalf("rework edit failed: %s", p.notice)
	}
	if err := p.graph.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStarGraphAtomicSummaryAndSharedPortUndo(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	p := w.p
	w.press("+", "ctrl+s", "home")
	base := cloneStarGraph(p.graph)
	link := func() { w.press("l", "down", "down", "right", "ctrl+s") }
	link()
	if len(p.graph.Edges) != 4 || len(p.graph.Nodes[0].Outputs) != 1 {
		t.Fatal("shared output not reused")
	}
	link()
	w.press("ctrl+z")
	if !reflect.DeepEqual(base, p.graph) {
		t.Fatal("undo of shared link removed an earlier port, or duplicate link polluted undo")
	}
	for _, problem := range []string{"wrong-type", "duplicate", "occupied", "limit"} {
		p.graph = cloneStarGraph(base)
		switch problem {
		case "wrong-type":
			p.graph.Nodes[0].Outputs[0].TypeID = "unrelated"
		case "duplicate":
			p.graph.Nodes[0].Outputs = append(p.graph.Nodes[0].Outputs, p.graph.Nodes[0].Outputs[0])
		case "occupied":
			p.graph.Edges = append(p.graph.Edges, workflow.Edge{EdgeID: "other", Kind: workflow.Artifact, From: "planet", To: p.graph.Nodes[2].NodeID, OutputPort: "other", InputPort: "task_summary"})
		case "limit":
			for len(p.graph.Edges) < 255 {
				p.graph.Edges = append(p.graph.Edges, p.graph.Edges[0])
			}
		}
		before := cloneStarGraph(p.graph)
		link()
		if p.form == nil || !reflect.DeepEqual(before, p.graph) {
			t.Fatalf("%s left a partial graph", problem)
		}
		w.press("esc")
	}
}

func TestStarGraphDiagnosticLocationAndPlainView(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	p := w.p
	w.pin()
	p.graph.Nodes = append(p.graph.Nodes, workflow.Node{NodeID: "门", Kind: workflow.HumanGate}, workflow.Node{NodeID: "交付", Kind: workflow.HumanGate})
	p.graph.TerminalIDs = []string{"交付"}
	p.graph.Edges = append(p.graph.Edges, workflow.Edge{Kind: workflow.Precedes, From: "planet", To: "门", EdgeID: "a"},
		workflow.Edge{Kind: workflow.Precedes, From: "门", To: "planet", EdgeID: "b"}, workflow.Edge{Kind: workflow.Precedes, From: "门", To: "交付", EdgeID: "c"})
	if cmd := w.press("v"); cmd != nil || p.cursor != 1 || !strings.Contains(p.notice, "cycle") {
		t.Fatalf("cycle not located: %s", p.notice)
	}
	if cmd := w.press("ctrl+s"); cmd != nil || p.confirm != "" {
		t.Fatal("invalid graph reached submission")
	}
	p.graph.Edges[1].OutputPort = "missing"
	w.press("v")
	if p.cursor != len(p.graph.Nodes)+1 || !strings.Contains(p.notice, "ports") {
		t.Fatal("did not locate broken artifact edge")
	}
	p.graph.DisplayName = "\x1b[31mapi_key=private-test-key\n"
	for _, width := range []int{18, 30, 80} {
		view := p.view(w.m, width, 9)
		if strings.Contains(view, "\x1b") || strings.Contains(view, "private") || strings.Count(view, "\n") >= 9 {
			t.Fatalf("unsafe view: %q", view)
		}
		for _, line := range strings.Split(view, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("overflow at %d: %q", width, line)
			}
		}
	}
	w.press("g", "enter", "ctrl+u")
	p.paste(w.m, "a\nb")
	if p.form.editor.text != "" {
		t.Fatal("line injection accepted")
	}
	p.paste(w.m, "sk-examplePrivateKey")
	if strings.Contains(p.view(w.m, 18, 9), "Private") {
		t.Fatal("cropped secret exposed")
	}
	w.press("enter")
	if p.form.editor == nil {
		t.Fatal("secret accepted into draft")
	}
}

func TestStarGraphLayoutPreviewDoesNotEdit(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	p := w.p
	w.m.motion.plain = false
	before := cloneStarGraph(p.graph)
	text := p.view(w.m, 111, 18)
	for _, line := range strings.Split(text, "\n") {
		if ansi.StringWidth(line) > 111 {
			t.Fatalf("preview overflows: %q", line)
		}
	}
	if !strings.Contains(text, "{S01}") || !strings.Contains(text, "[P02]") || !reflect.DeepEqual(before, p.graph) {
		t.Fatal("layout preview missing or changed the declaration")
	}
	p.key(w.m, tea.KeyPressMsg{Mod: tea.ModAlt, Code: tea.KeyRight})
	if n := p.graph.Nodes[0]; n.Layout == nil || n.Layout.X != 8 || p.graph.Nodes[1].Layout != nil {
		t.Fatal("movement did not target a single node")
	}
	w.press("ctrl+z")
	if !reflect.DeepEqual(before, p.graph) {
		t.Fatal("movement undo did not restore automatic slots")
	}
}
