package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (p *starControl) options(m *coreModel) []controlOption {
	var rows []controlOption
	add := func(op, id, label string) { rows = append(rows, controlOption{op: op, id: id, label: label}) }
	switch p.page {
	case "decision", "menu":
		if d := p.decision(); d != nil {
			for _, a := range d.Actions {
				switch a {
				case "resolve_run":
					if d.Kind == "lost_run" {
						add(a, "failed", "失租 · 记为失败")
						add(a, "cancelled", "失租 · 记为取消")
					}
				case "continue", "redirect", "amend", "terminate":
					if d.Kind == "needs_decision" {
						add(a, "", map[string]string{"continue": "继续运行", "redirect": "重定向", "amend": "调整参数并继续", "terminate": "永久终止实例"}[a])
					}
				}
			}
		}
		if p.page == "menu" {
			if p.canSupplement() {
				add("supplement", "", "补充要求")
			}
			if p.active() && m.client.Negotiated().Allows(localipc.GetInteraction) {
				add("interact", "", "审批和提问")
			}
			if p.canCancelTask() && m.client.Negotiated().Allows(localipc.CancelTask) {
				add("cancel_task", p.selected.NodeID, "取消本次执行 · "+p.selected.NodeID)
			}
			if p.active() && m.client.Negotiated().Allows("cancel_run") {
				add("cancel_run", "", "取消整轮 · 保留实例")
			}
			if m.stars.controls.find("") != nil {
				add("receipt", "", "核对控制回执")
			}
		}
	case "redirect":
		for _, def := range p.graph().Nodes {
			if def.Kind != workflow.Star && p.node(def.NodeID).Ready {
				add("node", def.NodeID, "就绪 · "+starsKind(def.Kind)+" "+def.NodeID)
			}
		}
		for _, def := range p.graph().Edges {
			e := p.snapshot.Items["edge/"+def.EdgeID].Edge
			if def.Kind == workflow.Rework && e.ReviewSeq > 0 && e.RemainingReworks > 0 {
				add("edge", e.EdgeID, fmt.Sprintf("返工 %s · %s → %s · 审阅 #%d", e.EdgeID, def.From, def.To, e.ReviewSeq))
			}
		}
	case "amend":
		add("apply", "", "核对调整并继续")
		limit := func(kind, id, label string, old, highest int) {
			if highest <= old {
				return
			}
			row := controlOption{op: kind, id: id, label: fmt.Sprintf("%s · %d", label, old), old: old, max: highest}
			if n := p.limits[kind+"/"+id]; n != 0 {
				row.label += fmt.Sprintf(" → %d", n)
			}
			rows = append(rows, row)
		}
		limit("total", "", "总尝试上限", p.state().TotalAttempts+p.state().RemainingAttempts, 1024)
		for _, def := range p.graph().Nodes {
			if def.Kind == workflow.Planet {
				n := p.node(def.NodeID)
				limit("retry", n.NodeID, "重试 "+n.NodeID, n.Retries+n.RemainingRetries, 8)
			}
		}
		for _, def := range p.graph().Edges {
			if def.Kind == workflow.Rework {
				e := p.snapshot.Items["edge/"+def.EdgeID].Edge
				limit("rework", e.EdgeID, "返工 "+e.EdgeID, e.Reworks+e.RemainingReworks, min(8, p.graph().Limits.MaxReworksPerEdge))
			}
		}
		add("target", p.override, "下次尝试节点 · "+p.override+"（← → 切换）")
		label := "下次输入"
		if e := m.stars.controls.drafts[p.inputKey()]; e != nil && e.text != "" {
			label += fmt.Sprintf(" · 草稿 %d 字节", len(e.text))
		}
		add("input", p.override, label)
		if p.modelAllowed() {
			label = "下次模型 · 自动分配"
			if p.model != nil {
				label = "下次模型 · " + p.model.Model
			}
			add("model", p.override, label)
		}
	case "models":
		add("clear", "", "清除本次指定")
		for i, item := range p.models {
			name := item.Model
			if item.ProviderID == "" {
				add("pick", strconv.Itoa(i), "无目录权限 · 手填完整引用，由 Core 核对")
				continue
			} else if name == "" {
				name = item.ProviderID + "/… 手填"
			}
			add("pick", strconv.Itoa(i), item.Driver+" · "+name)
		}
	}
	return rows
}

func (p *starControl) activate(m *coreModel, o controlOption) tea.Cmd {
	switch o.op {
	case "supplement":
		p.supplement(m)
	case "interact":
		return p.interactions(m)
	case "receipt":
		m.openControlReceipt(m.stars.controls.find(""))
	case "continue", "terminate":
		p.decide(o.op, o.label, localipc.WorkflowDecisionArgs{}, nil)
	case "redirect":
		p.show("redirect")
	case "node":
		p.decide("redirect", "转至 "+o.id, localipc.WorkflowDecisionArgs{NodeID: o.id}, nil)
	case "edge":
		edge := p.snapshot.Items["edge/"+o.id].Edge
		p.decide("redirect", o.label, localipc.WorkflowDecisionArgs{EdgeID: o.id, ReviewSeq: edge.ReviewSeq}, nil)
	case "amend":
		p.show("amend")
		if p.limits == nil {
			p.limits = make(map[string]int)
			p.override = p.selected.NodeID
			if def, _ := p.graph().Node(p.override); def.Kind == workflow.HumanGate {
				p.override = p.graph().StarID()
			}
		}
	case "total", "retry", "rework":
		p.scroll = 0
		p.editor = &coreAnswerEditor{}
		if n := p.limits[o.op+"/"+o.id]; n != 0 {
			p.editor.insert(strconv.Itoa(n))
		}
		p.edit = o
	case "target":
		p.cycleTarget(1)
	case "input":
		p.scroll = 0
		p.editor = m.stars.controls.draft(p.inputKey())
		p.edit = controlOption{op: o.op, id: o.id, label: "下次输入 · " + o.id, max: workflow.MaxPublicationBytes}
	case "model":
		return p.loadModels()
	case "clear":
		p.model = nil
		p.show("amend")
	case "pick":
		i, _ := strconv.Atoi(o.id)
		item := p.models[i]
		if item.Model == "" {
			p.scroll = 0
			p.edit = controlOption{op: "manual", id: o.id, label: "手填完整模型引用", max: 1024}
			p.editor = &coreAnswerEditor{}
			if item.ProviderID != "" {
				p.editor.insert(item.ProviderID + "/")
			}
		} else {
			item.Manual = false
			p.model = &item
			p.show("amend")
		}
	case "apply":
		p.amend(m)
	case "resolve_run":
		p.confirm(controlReview{label: o.label, effects: true, params: localipc.WorkflowResolveRunParams{
			Workspace: p.row.Workspace, TreeID: p.row.TreeID, RunID: p.runID(), ExpectedStateSeq: p.snapshot.StateSeq,
			PendingID: p.decision().PendingID, State: o.id,
		}, detail: []string{"先查文件、命令和外部服务。裁决撤销旧审批并结算原轮，保留已用次数和已确认结果，不能证明外部进程已回收。", "默认转入人工决策，不自动续跑。T 切换同时终止实例。"}})
	case "cancel_task":
		n := p.selected
		p.confirm(controlReview{label: o.label, params: localipc.CancelTaskParams{Workspace: p.row.Workspace, TreeID: p.row.TreeID, RunID: p.runID(), TaskID: n.TaskID, AdmissionSeq: n.AdmissionSeq},
			detail: []string{fmt.Sprintf("任务 %s · 执行 #%d · 尝试 %d", n.TaskID, n.AdmissionSeq, n.AttemptNo), "只请求取消本次执行和它的子任务，恒星仍可继续。"}})
	case "cancel_run":
		p.confirm(controlReview{label: o.label, params: localipc.RunParams{TreeID: p.row.TreeID, RunID: p.runID()},
			detail: []string{"请求停止本轮恒星及其下属执行，保留实例，可能进入人工决策。"}})
	}
	return nil
}

func (p *starControl) decide(action, label string, args localipc.WorkflowDecisionArgs, detail []string) {
	d := p.decision()
	if d == nil || d.Kind != "needs_decision" || !slices.Contains(d.Actions, action) {
		p.note = controlStale
		return
	}
	v := localipc.WorkflowDecideParams{Workspace: p.row.Workspace, TreeID: p.row.TreeID, PendingID: d.PendingID, ExpectedStateSeq: p.snapshot.StateSeq, Action: action, Args: args}
	if action != "terminate" {
		detail = append(detail, "新轮次沿用已有权限和已用次数，调用可能计费。")
	}
	p.confirm(controlReview{label: label, params: v, detail: detail, terminate: action == "terminate", effects: d.Reason == workflow.WriteUnconfirmed && action != "terminate"})
}

func (p *starControl) inputKey() controlDraftKey {
	key := p.draftKey()
	key.run, key.pending, key.node, key.version = p.runID(), p.decision().PendingID, p.override, p.snapshot.StateSeq
	return key
}

func (p *starControl) cycleTarget(step int) {
	nodes := p.graph().Nodes
	i := slices.IndexFunc(nodes, func(n workflow.Node) bool { return n.NodeID == p.override })
	for {
		i = (i + step + len(nodes)) % len(nodes)
		if nodes[i].Kind != workflow.HumanGate {
			break
		}
	}
	if p.override != nodes[i].NodeID {
		p.override, p.model = nodes[i].NodeID, nil
	}
}

func (p *starControl) amend(m *coreModel) {
	var args localipc.WorkflowDecisionArgs
	var detail []string
	for _, o := range p.options(m) {
		n := p.limits[o.op+"/"+o.id]
		if n == 0 {
			continue
		}
		switch o.op {
		case "total":
			args.MaxTotalAttempts = &n
		case "retry":
			if args.MaxRetries == nil {
				args.MaxRetries = make(map[string]int)
			}
			args.MaxRetries[o.id] = n
		case "rework":
			if args.MaxReworks == nil {
				args.MaxReworks = make(map[string]int)
			}
			args.MaxReworks[o.id] = n
		}
		detail = append(detail, o.label)
	}
	if e := m.stars.controls.drafts[p.inputKey()]; e != nil && e.text != "" {
		if !controlText(e.text, workflow.MaxPublicationBytes) {
			p.note = "核对下次输入，不能含凭据或仅有空白"
			return
		}
		args.NodeID, args.Input = p.override, e.text
		detail = append(detail, "下次输入 · "+p.override, e.text)
	}
	if p.model != nil {
		if !p.modelAllowed() {
			p.note = controlStale
			return
		}
		args.NodeID, args.Model = p.override, p.model.Model
		detail = append(detail, "换模 · "+p.override+" → "+p.model.Driver+" "+args.Model, "强度继承默认值。恒星只改新一轮，行星首次绑定后沿用。原权限方案仍由 Core 核准。")
	}
	if len(detail) == 0 {
		p.note = "请先提高上限、填写下次输入或选择模型"
		return
	}
	p.decide("amend", "调整参数并继续", args, detail)
	if p.review != nil && args.Input != "" {
		p.review.draft = p.inputKey()
	}
}

func (p *starControl) modelAllowed() bool {
	def, ok := p.graph().Node(p.override)
	if !ok || def.ProfileRef == nil || def.Model != "" || def.Kind == workflow.HumanGate || def.Kind == workflow.Planet && p.node(p.override).TaskID != "" {
		return false
	}
	profile := p.graph().Profile(def.NodeID)
	return profile.DefaultSlot && profile.Kind == def.Kind
}

func (p *starControl) loadModels() tea.Cmd {
	if !p.modelAllowed() {
		p.note = "无法核实运行模型目录"
		return nil
	}
	def, _ := p.graph().Node(p.override)
	frozen := *p
	return p.query("核对运行目录和绑定", func(ctx context.Context, c *coreclient.Client) starControlReadMsg {
		models, err := frozen.readModels(ctx, c, def)
		return starControlReadMsg{err: err, apply: func(m *coreModel, p *starControl) tea.Cmd {
			p.show("models")
			p.models = models
			if len(models) == 0 {
				p.note = "没有可用候选，恒星仅限 Native"
			}
			return nil
		}}
	})
}

func (p *starControl) readModels(ctx context.Context, c *coreclient.Client, def workflow.Node) ([]localipc.CatalogItem, error) {
	if def.Kind == workflow.Star {
		root, err := p.readRoot(ctx, c)
		if err != nil {
			return nil, err
		}
		if root.Selection.Driver != driver.NativeID {
			return nil, nil
		}
	}
	// A workflow-only connection may submit a reference, but cannot
	// browse the catalog. Core still verifies the actual driver and grant.
	if !c.Negotiated().Allows(localipc.ConfigCatalog) {
		return []localipc.CatalogItem{{Manual: true}}, nil
	}
	req := localipc.ConfigCatalogParams{View: "running"}
	seen := map[string]bool{}
	manual := map[string]bool{}
	var rows []localipc.CatalogItem
	for {
		v, err := c.ConfigCatalog(ctx, req)
		if err != nil {
			return nil, err
		}
		if v.Catalog.View != req.View || seen[req.Cursor] {
			return nil, localipc.Error{Code: localipc.CodeProtocolError}
		}
		seen[req.Cursor] = true
		for _, item := range v.Catalog.Items {
			if !item.Enabled || item.Driver == "antigravity" || item.Model == "" && !item.Manual ||
				starUnsafe(item.Model, false) || starSensitive(item.Model) || starSensitive(item.ProviderID) {
				continue
			}
			if def.Kind == workflow.Star {
				if item.Driver != driver.NativeID || item.Capabilities.HostTasks.State == "blocked" {
					continue
				}
			} else if item.Capabilities.Child.State == "blocked" {
				continue
			}
			if item.Model != "" {
				rows = append(rows, item)
			}
			if item.Manual && !manual[item.ProviderID] {
				item.Model = ""
				rows = append(rows, item)
				manual[item.ProviderID] = true
			}
		}
		req.Cursor = v.Catalog.NextCursor
		if req.Cursor == "" {
			return rows, nil
		}
	}
}
