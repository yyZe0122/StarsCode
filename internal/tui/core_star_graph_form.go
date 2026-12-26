package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type graphField struct {
	key, label, value string
	options           []string
}

type graphForm struct {
	kind      string
	index, at int
	fields    []graphField
	editor    *coreAnswerEditor
}

func (f *graphForm) add(key, label, value string, options ...string) {
	f.fields = append(f.fields, graphField{key, label, value, options})
}

func (f *graphForm) value(key string) string {
	for _, field := range f.fields {
		if field.key == key {
			return field.value
		}
	}
	return ""
}

func (p *starGraph) settings() {
	w := p.graph
	f := &graphForm{kind: "星链设置"}
	f.add("name", "名称", w.DisplayName)
	if p.base == nil {
		f.add("id", "星链 ID", w.WorkflowID)
		if p.workspace != "" {
			f.add("scope", "保存层", string(p.scope), "global", "workspace", "project")
		}
	}
	f.add("retry", "默认重试 0–8", strconv.Itoa(w.Limits.DefaultNodeRetries))
	f.add("rework", "单边返工 0–8", strconv.Itoa(w.Limits.MaxReworksPerEdge))
	f.add("total", "总尝试 1–1024", strconv.Itoa(w.Limits.MaxTotalAttempts))
	p.form = f
}

func (p *starGraph) nodeForm(index int) {
	w := p.graph
	f := &graphForm{kind: "节点", index: index}
	n := workflow.Node{Kind: workflow.Star}
	if index >= 0 {
		n = w.Nodes[index]
	} else {
		if slices.ContainsFunc(w.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.Star }) {
			n.Kind = workflow.Planet
		}
		n.NodeID = graphNextID("node", func(id string) bool { return graphNodeIndex(w, id) != -1 })
		f.add("kind", "种类", string(n.Kind), "star", "planet", "human_gate")
	}
	f.add("id", "节点 ID", n.NodeID)
	f.nodeFields(n)
	p.form = f
}

func (f *graphForm) nodeFields(n workflow.Node) {
	if n.Kind != workflow.Star {
		f.add("required", "必经", strconv.FormatBool(n.Required == nil || *n.Required), "true", "false")
	}
	if n.Kind == workflow.Planet {
		retries := ""
		if n.MaxRetries != nil {
			retries = strconv.Itoa(*n.MaxRetries)
		}
		f.add("retry", "重试 0–8，空为默认", retries)
	}
	if n.Kind != workflow.HumanGate {
		f.add("model", "模型 实例/模型键，空为继承", n.Model)
	}
	x, y := "", ""
	if n.Layout != nil {
		x, y = strconv.Itoa(n.Layout.X), strconv.Itoa(n.Layout.Y)
	}
	f.add("x", "布局 X，空为自动", x)
	f.add("y", "布局 Y，空为自动", y)
}

func (p *starGraph) portForm(index int) {
	n := p.graph.Nodes[p.cursor]
	f := &graphForm{kind: "端口", index: index}
	port := workflow.Port{PortID: graphNextID("port", func(id string) bool {
		for _, ports := range [][]workflow.Port{n.Inputs, n.Outputs} {
			if slices.ContainsFunc(ports, func(v workflow.Port) bool { return v.PortID == id }) {
				return true
			}
		}
		return false
	}), TypeID: "text", Modality: "text"}
	out := n.Kind == workflow.Star
	if index >= 0 {
		port, out = graphPort(n, index)
	} else if n.Kind == workflow.Planet {
		f.add("direction", "方向", "input", "input", "output")
	}
	if out {
		f.kind = "输出端口"
	} else if index >= 0 || n.Kind == workflow.HumanGate {
		f.kind = "输入端口"
	}
	f.add("id", "端口 ID", port.PortID)
	f.add("type", "类型 ID", port.TypeID)
	f.add("modality", "模态", port.Modality, "text", "image", "video")
	p.form = f
}

const graphQuick = "委派 + task_summary"

func (p *starGraph) edgeForm(index int) {
	w := p.graph
	if len(w.Nodes) < 2 {
		p.notice = "请先添加至少两个节点"
		return
	}
	f := &graphForm{kind: "连线", index: index}
	ids := make([]string, 0, len(w.Nodes))
	for _, n := range w.Nodes {
		ids = append(ids, n.NodeID)
	}
	kinds := []string{workflow.Delegate, workflow.Precedes, workflow.Artifact, workflow.Rework}
	var e workflow.Edge
	if index >= 0 {
		e = w.Edges[index]
	} else {
		from := p.cursor
		if !p.nodeSelected() {
			from = 0
		}
		to := (from + 1) % len(w.Nodes)
		e.Kind = workflow.Precedes
		for i, n := range w.Nodes {
			if i != from && n.Kind != workflow.Star {
				to = i
				if w.Nodes[from].Kind != workflow.Star {
					break
				}
				if n.Kind == workflow.Planet {
					e.Kind = graphQuick
					break
				}
			}
		}
		e.From, e.To, e.EdgeID = ids[from], ids[to], graphEdgeID(w)
		kinds = append(kinds, graphQuick)
	}
	f.add("kind", "关系", e.Kind, kinds...)
	f.add("from", "起点", e.From, ids...)
	f.add("to", "目标", e.To, ids...)
	f.edgeFields(w, e)
	p.form = f
}

func (f *graphForm) edgeFields(w workflow.WorkflowV1, e workflow.Edge) {
	f.fields = f.fields[:3]
	if f.value("kind") == graphQuick {
		return
	}
	if e.EdgeID == "" {
		e.EdgeID = graphEdgeID(w)
	}
	f.add("id", "连线 ID", e.EdgeID)
	switch f.value("kind") {
	case workflow.Rework:
		if e.MaxReworks == 0 {
			e.MaxReworks = 1
		}
		f.add("count", "变更请求时返工次数", strconv.Itoa(e.MaxReworks))
	case workflow.Artifact:
		for _, side := range []string{"from", "to"} {
			label, port := "输出端口", e.OutputPort
			ids := []string{}
			i := graphNodeIndex(w, f.value(side))
			if i >= 0 {
				ports := w.Nodes[i].Outputs
				if side == "to" {
					ports, label, port = w.Nodes[i].Inputs, "输入端口", e.InputPort
				}
				for _, v := range ports {
					ids = append(ids, v.PortID)
				}
			}
			if len(ids) > 0 && port == "" {
				port = ids[0]
			}
			f.add(side+"Port", label, port, ids...)
		}
	}
}

func (p *starGraph) formKey(msg tea.KeyPressMsg) {
	f := p.form
	key := msg.String()
	if editor := f.editor; editor != nil {
		switch key {
		case "esc":
			f.editor = nil
		case "ctrl+u":
			*editor = coreAnswerEditor{}
		case "enter", "tab":
			if starSensitive(editor.text) {
				p.notice = "疑似凭据，请勿写入模板"
				return
			}
			f.fields[f.at].value = editor.text
			f.editor = nil
			if key == "tab" {
				f.at++
			}
		case "shift+enter", "ctrl+j":
		default:
			if connectLine(msg.Text) && len(editor.text)+len(msg.Text) <= workflow.MaxWorkflowBytes {
				editor.key(msg)
			}
		}
		return
	}
	switch key {
	case "esc":
		p.form = nil
	case "up", "shift+tab":
		f.at = max(0, f.at-1)
	case "down", "tab":
		f.at = min(len(f.fields), f.at+1)
	case "home":
		f.at = 0
	case "end":
		f.at = len(f.fields)
	case "enter", "left", "right", "ctrl+s":
		if key == "ctrl+s" || key == "enter" && f.at == len(f.fields) {
			if note := p.applyForm(f); note != "" {
				p.notice = note
			}
			return
		}
		if f.at == len(f.fields) {
			return
		}
		field := &f.fields[f.at]
		if len(field.options) == 0 {
			if key == "enter" {
				f.editor = &coreAnswerEditor{text: field.value, cursor: len(field.value)}
			}
			return
		}
		field.value = connectCycle(field.options, field.value, key == "left")
		if f.kind == "节点" && field.key == "kind" {
			f.fields = f.fields[:2]
			f.nodeFields(workflow.Node{Kind: workflow.Kind(field.value)})
		}
		if f.kind == "连线" && f.at < 3 {
			count, _ := strconv.Atoi(f.value("count"))
			e := workflow.Edge{EdgeID: f.value("id"), MaxReworks: count}
			if field.key != "from" {
				e.OutputPort = f.value("fromPort")
			}
			if field.key != "to" {
				e.InputPort = f.value("toPort")
			}
			f.edgeFields(p.graph, e)
		}
	}
}

func graphNumber(v string, low, high int) (int, bool) {
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= low && n <= high
}

func (p *starGraph) applyForm(f *graphForm) string {
	w := cloneStarGraph(p.graph)
	scope, cursor := p.scope, p.cursor
	id := f.value("id")
	if f.kind != "星链设置" && f.value("kind") != graphQuick && !driver.ValidProfileID(id) {
		return "ID 须为 1–64 个字符，不能全为空白"
	}
	switch f.kind {
	case "星链设置":
		if p.base == nil {
			if !driver.ValidProfileID(id) {
				return "星链 ID 无效"
			}
			w.WorkflowID = id
			if p.workspace != "" {
				scope = driver.Scope(f.value("scope"))
			}
		}
		w.DisplayName = f.value("name")
		if strings.TrimSpace(w.DisplayName) == "" {
			return "请填写名称"
		}
		retry, ok := graphNumber(f.value("retry"), 0, 8)
		rework, ok2 := graphNumber(f.value("rework"), 0, 8)
		total, ok3 := graphNumber(f.value("total"), 1, 1024)
		if !ok || !ok2 || !ok3 {
			return "请按各字段范围填写整数预算"
		}
		w.Limits = workflow.Limits{DefaultNodeRetries: retry, MaxReworksPerEdge: rework, MaxTotalAttempts: total}
	case "节点":
		if note := f.applyNode(&w); note != "" {
			return note
		}
		cursor = graphNodeIndex(w, id)
	case "连线":
		if note := f.applyEdge(&w); note != "" {
			return note
		}
		if f.value("kind") != graphQuick {
			cursor = len(w.Nodes) + f.index
			if f.index < 0 {
				cursor = len(w.Nodes) + len(w.Edges) - 1
			}
		}
	default:
		if note := f.applyPort(&w, p.cursor); note != "" {
			return note
		}
	}
	return p.change(w, scope, cursor)
}

func (f *graphForm) applyNode(w *workflow.WorkflowV1) string {
	id := f.value("id")
	at := graphNodeIndex(*w, id)
	if at != -1 && at != f.index {
		return "节点 ID 已存在"
	}
	n := workflow.Node{Kind: workflow.Kind(f.value("kind"))}
	if f.index >= 0 {
		n = w.Nodes[f.index]
		if graphNodeIndex(*w, n.NodeID) == f.index {
			for i := range w.Edges {
				e := &w.Edges[i]
				if e.From == n.NodeID {
					e.From = id
				}
				if e.To == n.NodeID {
					e.To = id
				}
			}
			for i, v := range w.TerminalIDs {
				if v == n.NodeID {
					w.TerminalIDs[i] = id
				}
			}
		}
	}
	n.NodeID = id
	if n.Kind != workflow.Star {
		n.Required = new(f.value("required") == "true")
	}
	n.MaxRetries = nil
	if v := f.value("retry"); v != "" {
		retry, ok := graphNumber(v, 0, 8)
		if !ok {
			return "节点重试须为 0–8"
		}
		n.MaxRetries = &retry
	}
	n.Model = f.value("model")
	if n.Model != "" && !workflow.ValidModel(n.Model) {
		return "模型须为完整的实例/模型键"
	}
	n.Layout = nil
	if f.value("x") != "" || f.value("y") != "" {
		x, ok := graphNumber(f.value("x"), -32768, 32767)
		y, ok2 := graphNumber(f.value("y"), -32768, 32767)
		if !ok || !ok2 {
			return "X、Y 均须为 -32768 至 32767 的整数或同时留空"
		}
		n.Layout = &workflow.Layout{X: x, Y: y}
	}
	if f.index < 0 {
		w.Nodes = append(w.Nodes, n)
	} else {
		w.Nodes[f.index] = n
	}
	return ""
}

func (f *graphForm) applyPort(w *workflow.WorkflowV1, cursor int) string {
	n := &w.Nodes[cursor]
	if graphNodeIndex(*w, n.NodeID) != cursor {
		return "请先修正重复节点 ID"
	}
	out := f.kind == "输出端口" || f.value("direction") == "output"
	at, ports := f.index, &n.Inputs
	if out {
		ports = &n.Outputs
		if at >= 0 {
			at -= len(n.Inputs)
		}
	}
	port := workflow.Port{PortID: f.value("id"), TypeID: f.value("type"), Modality: f.value("modality")}
	if !driver.ValidProfileID(port.TypeID) {
		return "类型 ID 无效"
	}
	for i, v := range *ports {
		if i != at && v.PortID == port.PortID {
			return "同方向端口 ID 重复"
		}
	}
	if at < 0 {
		*ports = append(*ports, port)
	} else {
		old := (*ports)[at].PortID
		(*ports)[at] = port
		if old != port.PortID && !slices.ContainsFunc(*ports, func(v workflow.Port) bool { return v.PortID == old }) {
			for i := range w.Edges {
				e := &w.Edges[i]
				if out && e.From == n.NodeID && e.OutputPort == old {
					e.OutputPort = port.PortID
				}
				if !out && e.To == n.NodeID && e.InputPort == old {
					e.InputPort = port.PortID
				}
			}
		}
	}
	return ""
}

func (f *graphForm) applyEdge(w *workflow.WorkflowV1) string {
	e := workflow.Edge{EdgeID: f.value("id"), Kind: f.value("kind"), From: f.value("from"), To: f.value("to")}
	from, to := graphNodeIndex(*w, e.From), graphNodeIndex(*w, e.To)
	if from < 0 || to < 0 || from == to || w.Nodes[to].Kind == workflow.Star {
		return "端点缺失、重复、相同或指向恒星"
	}
	a, b := w.Nodes[from], w.Nodes[to]
	switch e.Kind {
	case graphQuick:
		return graphSummary(w, from, to)
	case workflow.Delegate:
		if a.Kind != workflow.Star || b.Kind != workflow.Planet {
			return "只能从恒星委派到行星"
		}
	case workflow.Rework:
		if a.Kind == workflow.Star || b.Kind != workflow.Planet {
			return "返工只能由行星或人工门退回前序行星"
		}
		count, ok := graphNumber(f.value("count"), 1, w.Limits.MaxReworksPerEdge)
		if !ok {
			return "返工次数须大于零且不能超过单边预算"
		}
		e.On, e.MaxReworks = workflow.ChangesRequested, count
	case workflow.Artifact:
		e.OutputPort, e.InputPort = f.value("fromPort"), f.value("toPort")
		x := slices.IndexFunc(a.Outputs, func(port workflow.Port) bool { return port.PortID == e.OutputPort })
		y := slices.IndexFunc(b.Inputs, func(port workflow.Port) bool { return port.PortID == e.InputPort })
		if x < 0 || y < 0 || a.Outputs[x].TypeID != b.Inputs[y].TypeID || a.Outputs[x].Modality != b.Inputs[y].Modality {
			return "产物两端须有类型和模态相同的端口，按 P 编辑端口"
		}
	}
	for i, old := range w.Edges {
		if i == f.index {
			continue
		}
		if old.EdgeID == e.EdgeID {
			return "连线 ID 重复"
		}
		if old.Kind != e.Kind || old.To != e.To {
			continue
		}
		if e.Kind == workflow.Artifact {
			if old.InputPort == e.InputPort {
				return "输入端口已有生产者"
			}
		} else if e.Kind == workflow.Delegate || old.From == e.From {
			return "相同关系的连线已存在"
		}
	}
	if f.index < 0 {
		w.Edges = append(w.Edges, e)
	} else {
		w.Edges[f.index] = e
	}
	return ""
}
