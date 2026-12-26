package tui

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type controlPage struct {
	title, info, note, keys string
	lines                   []string
	width, anchor           int
}

func (b *controlPage) add(lines ...string) {
	for _, text := range lines {
		b.lines = append(b.lines, coreWrappedLines(inspectBody(text), b.width)...)
	}
}
func (b *controlPage) option(label string, selected bool) {
	prefix := "  "
	if selected {
		prefix = "› "
		b.anchor = len(b.lines)
	}
	b.add(prefix + label)
}
func (b *controlPage) editor(e coreAnswerEditor) {
	if starSensitive(e.text) {
		b.add("〔疑似凭据，已隐藏〕")
		return
	}
	b.lines = append(b.lines, ansi.Truncate(connectTextLine(coreAnswerEditorText(e, b.width)), b.width, "…"))
}

func (p *starControl) move(m *coreModel, key string) {
	b := p.content(m)
	p.scroll = starsMove(key, p.scroll, max(1, len(b.lines)-m.starsPage()+1), m.starsPage())
}

func (p *starControl) reveal(m *coreModel) {
	b := p.content(m)
	p.scroll = max(0, min(b.anchor, max(p.scroll, b.anchor+1-m.starsPage())))
}

func (p *starControl) view(m *coreModel) (string, []string, string, string, string) {
	b := p.content(m)
	if len(b.lines) > m.starsPage() {
		b.info = fmt.Sprintf("Pg↑↓ %d/%d · ", min(p.scroll+m.starsPage(), len(b.lines)), len(b.lines)) + b.info
	}
	return starText(b.title), m.starsScrolled(b.lines, p.scroll), starText(b.info), starText(cmp.Or(p.note, b.note)), b.keys
}

func (p *starControl) content(m *coreModel) controlPage {
	b := controlPage{width: m.width, title: "更多操作", keys: "↑↓ 选择  Enter 打开  Esc 返回", note: "PgUp/PgDn 核对详情"}
	if p.receipt != nil {
		p.receiptPage(m, &b)
		return b
	}
	if !p.current(m) || p.page == "expired" {
		b.title, b.keys = "操作已失效", "Esc 返回  R 重读"
		b.add(controlStale)
		return b
	}
	b.info = fmt.Sprintf("%s · 图 #%d · %s", starsProject(p.row), p.snapshot.StateSeq, p.selected.NodeID)
	switch {
	case p.read != nil:
		b.title, b.keys = p.read.label, "Esc 返回"
		b.add("正在读取，请稍候")
	case p.review != nil:
		p.reviewPage(&b)
	case p.editor != nil:
		o := p.edit
		b.title = o.label
		b.editor(*p.editor)
		b.keys = "Enter 完成  Esc 返回  Ctrl+U 清空"
		b.note = fmt.Sprintf("%d / %d 字节 · Shift+Enter 换行", len(p.editor.text), o.max)
		switch o.op {
		case "total", "retry", "rework":
			b.note = fmt.Sprintf("新上限 %d–%d · 留空不改", o.old+1, o.max)
		case "supplement":
			b.keys = "Enter 核对  Esc 暂存  Ctrl+U 清空"
			b.add("每次最多 128 KiB。补充不打断当前任务或人工门，收下后仍须恒星处理。", fmt.Sprintf("补充待处理 %d", p.state().PendingRequirements))
		case "manual":
			b.note = "继承默认强度，由 Core 核对"
		case "feedback":
			b.add("仅拒绝时提交，留空不附意见。")
		case "export":
			b.note = "Enter 核对 · Esc 返回 · Ctrl+U 清空"
			b.add("在原工作目录已有子目录中创建新文件，例如 images/cover.webp。", p.row.Workspace, p.media.source())
		}
		p.identity(&b)
	case p.media != nil:
		p.mediaPage(&b)
	case p.preview != nil:
		p.previewPage(&b)
	case p.page == "interaction":
		p.cardPage(m, &b)
	default:
		switch p.page {
		case "decision":
			b.title = "处理当前待项"
		case "amend":
			b.title = "调整参数并继续"
			b.note = "← → 切节点 · Enter 编辑 · Home 回到核对"
		case "redirect":
			b.title = "选择下一步"
		case "models":
			b.title = "下次模型 · 继承默认强度"
		}
		rows := p.options(m)
		if len(rows) == 0 {
			b.add("当前无可用操作")
		}
		for i, row := range rows {
			b.option(row.label, p.focus == i)
		}
		switch p.page {
		case "redirect":
			b.add("人工门仍需审批，选择返工边只限定方向，实际返工才扣次。")
		case "amend":
			b.add("填写提高后的上限，留空不改。新恒星轮和每次行星执行各花一次总尝试。", "只能指定一个节点的下次输入或模型，切节点保留文字并撤销换模。")
			if !p.modelAllowed() {
				b.add("固定角色、图中指定模型或已绑定任务的行星不可换模。")
			}
		case "models":
			b.add("恒星须为 Native。仅使用本机目录或手填引用，原权限方案和实际准入由 Core 复核。")
		}
		p.identity(&b)
	}
	return b
}

func (p *starControl) identity(b *controlPage) {
	b.add(starsProject(p.row), "树 "+p.row.TreeID)
	if id := p.runID(); id != "" {
		b.add("轮次 " + id)
	}
	st := p.state()
	b.add(fmt.Sprintf("图版本 #%d · 尝试已用 %d · 剩余 %d", p.snapshot.StateSeq, st.TotalAttempts, st.RemainingAttempts))
	if d := p.decision(); d != nil {
		b.add("待项 " + d.PendingID)
		if d.Reason != "" {
			reasons := map[string]string{workflow.SupervisorRequest: "恒星提请决定。请先在 B 任务记录中核对问题和拟改范围", workflow.WriteUnconfirmed: "原写入效果待核实", workflow.NoProgress: "本轮无进展", workflow.NoLegalNext: "没有合法下一步", workflow.TotalAttemptsExhausted: "总尝试耗尽", workflow.NodeRetriesExhausted: "节点重试耗尽", workflow.ReworksExhausted: "返工次数耗尽", workflow.RunCancelled: "本轮已取消"}
			b.add(cmp.Or(reasons[d.Reason], "自动续轮未启动，核实原配置和权限") + " · " + d.Reason)
		}
		if d.NodeID != "" {
			b.add(fmt.Sprintf("节点 %s · 尝试 %d", d.NodeID, d.AttemptNo))
		}
		if d.EdgeID != "" {
			b.add(fmt.Sprintf("返工边 %s · 审阅 #%d", d.EdgeID, d.ReviewSeq))
		}
	}
	if id := st.InFlight; id != "" {
		n := p.node(id)
		b.add(fmt.Sprintf("在途 %s · 执行 #%d · %s", id, n.AdmissionSeq, n.TaskID))
	}
	if st.PendingRequirements > 0 {
		b.add(fmt.Sprintf("补充待处理 %d", st.PendingRequirements))
	}
}

func (p *starControl) reviewPage(b *controlPage) {
	r := p.review
	b.title = "核对 · " + r.label
	b.keys = "→ 准备确认  Esc 返回"
	if p.armed {
		b.keys = "Enter 提交  ← 取消确认"
	}
	if _, ok := r.params.(localipc.MediaExportParams); ok {
		b.add(r.detail...)
		p.identity(b)
		b.note = "↑↓ 滚动核对 · Esc 返回"
		return
	}
	if _, ok := r.params.(localipc.WorkflowResolveRunParams); ok {
		b.add("T 同时终止实例 · " + controlCheck(r.terminate))
	}
	if r.terminate {
		b.add("永久终止整个实例，无法恢复。")
		if r.second {
			b.title = "再次确认永久终止"
			if p.armed {
				b.keys = "Enter 永久终止  ← 取消确认"
			}
		} else if p.armed {
			b.keys = "Enter 进入二次确认"
		}
	}
	if r.effects {
		b.add("Space " + controlCheck(r.checked) + " 我已核对原请求、文件和外部影响")
		if !r.checked {
			b.keys = "Space 核实影响  Esc 返回"
		}
	}
	b.add(r.label)
	p.identity(b)
	if p.card != nil {
		p.evidence(b)
	}
	b.add(r.detail...)
	b.note = "↑↓ 滚动核对 · Esc 返回"
}

func controlCheck(on bool) string {
	if on {
		return "[已选]"
	}
	return "[未选]"
}

func (p *starControl) receiptPage(m *coreModel, b *controlPage) {
	w := p.receipt
	list, key := m.stars.controls.pending, w.receiptQuery()
	b.title = fmt.Sprintf("控制请求 %d/%d", slices.Index(list, w)+1, len(list))
	b.keys = "R 查回执  V 人工核实  Tab 切换  Esc 返回"
	b.note = "待核实，锁定原任务。不会重发"
	if w.job != nil {
		b.note, b.keys = "正在提交，不能重复操作", "Esc 收起并保留锁定"
		if w.job.check {
			b.note = "正在查询原回执"
		}
	} else if p.manual {
		b.title, b.keys = "已逐笔核实实际结果？", "→ 准备解锁  Esc 返回"
		if p.armed {
			b.keys = "Enter 解除本笔锁定  ← 取消"
		}
	}
	if m.client.Negotiated().Allows(localipc.WorkflowView) {
		b.add(w.label, w.workspace)
	}
	b.add("树 " + w.tree)
	if w.run != "" {
		b.add("原轮 " + w.run)
	}
	if w.pending != "" {
		b.add("待项 " + w.pending)
	}
	if w.target != "" && m.client.Negotiated().Allows(localipc.WorkflowView) {
		b.add(w.target)
	}
	if w.seq > 0 {
		b.add(fmt.Sprintf("图版本 #%d", w.seq))
	}
	b.add("原实例 "+key.OriginInstance, "方法 "+key.Method, "请求 "+key.RequestID,
		"单独核实这笔请求后才能手动解锁。待项消失、另一端应答或进度变化均不能证明本笔成功。", "R 只查原回执 · V 人工核实 · Tab 切换 · Esc 返回")
}

func (p *starControl) evidence(b *controlPage) {
	d := p.card.detail
	b.add(interactionName(p.card.key.Pending))
	for _, entry := range d.Lineage {
		b.add(fmt.Sprintf("任务 %s · 执行 #%d", entry.TaskID, entry.AdmissionSeq))
	}
	if d.Kind != localipc.ApprovalKind {
		return
	}
	b.add("审批摘要", d.Summary, "影响 · "+coreEffects(driver.Permission(*d.Effects)))
	if p.gate == nil {
		if p.state().StrictAcceptance {
			b.add("若本项要求接受验收缺口，允许仅针对所列版本，待验证或未通过的结论保持原样。")
		}
		return
	}
	b.add("人工门 " + p.gate.NodeID)
	for i, in := range p.gate.Inputs {
		b.option(fmt.Sprintf("%s.%s → %s · 生产尝试 %d · %s · %s · %d 字节", in.NodeID, in.OutputPort, in.InputPort, in.AttemptNo, in.TypeID, in.Modality, in.Bytes), i == p.input)
		b.add("SHA-256 " + in.SHA256)
		if in.Modality != "text" && p.media == nil {
			b.add("仅媒体版本引用 · M 核对媒体")
		}
	}
}

func (p *starControl) cardPage(m *coreModel, b *controlPage) {
	card := p.card
	b.title = "本轮审批与提问"
	b.keys = "Esc 返回"
	if card == nil {
		b.add("按 Esc 返回执行图")
		return
	}
	b.title = fmt.Sprintf("%d/%d · %s", p.index+1, len(p.pending), interactionName(card.key.Pending))
	b.keys = "↑↓ 选择  Enter 核对  Tab 切卡  Esc 返回"
	b.note = "PgUp/PgDn 滚动 · Tab 切待项"
	p.evidence(b)
	if card.key.Kind == localipc.ApprovalKind {
		b.keys = "↑ 允许  ↓ 拒绝  Enter 核对  Esc 返回"
		if p.gate != nil {
			b.add("E 编辑拒绝意见（可选，8 KiB） · Ctrl+P/N 切输入 · P 核对文本和差异")
			if e := m.stars.controls.drafts[p.feedbackKey()]; e != nil && e.text != "" {
				b.add("拒绝时附此意见 · E 编辑", e.text)
			}
			b.note = "E 拒绝意见  P 材料  Ctrl+P/N 切输入"
			if len(p.gate.Inputs) > 0 && p.gate.Inputs[p.input].Modality != "text" {
				b.note = "M 核对媒体 · Ctrl+P/N 切输入 · P 差异"
				b.add("M 核对当前媒体 · 仅已核实的行星生成图可按 S 导出，预览和导出不提交审批。")
			}
		}
		b.option("允许本次", card.choice == 0)
		b.option("拒绝", card.choice == 1)
	} else {
		q := card.question()
		if g := card.group; g != nil {
			b.title += fmt.Sprintf(" · 第 %d/%d 题", g.index+1, len(g.drafts))
			b.add("Ctrl+P/N 切题 · Enter 下一题，最后核对整组")
			b.note = "Ctrl+P/N 切题 · Space 勾选"
		}
		b.add(q.Question)
		if q.Multiple {
			b.add("Space 勾选，可多选")
		}
		for i, label := range q.Options {
			if q.Multiple {
				label = controlCheck(card.selected[i]) + " " + label
			}
			b.option(label, card.choice == i)
			if i < len(q.Descriptions) && q.Descriptions[i] != "" {
				b.add(q.Descriptions[i])
			}
		}
		if !q.ChoiceOnly {
			b.option("手输答案（优先） · Ctrl+U 清空", card.manuallyFocused())
			b.editor(card.editor)
			if card.manuallyFocused() {
				b.anchor = len(b.lines) - 1
			}
		}
	}
	b.add("↑↓ 选择 · Enter 核对 · Tab 切待项 · Esc 返回")
	p.identity(b)
}

func (p *starControl) previewPage(b *controlPage) {
	v := p.preview
	b.title = "核对人工门输入 · " + v.Input.InputPort
	b.keys = "↑↓ 滚动  Tab 文件  Enter 详情  Esc 返回"
	b.note = "N 下页  R 首页  Esc 返回审批"
	if diff := v.Diff.Preview; diff != nil {
		b.add(diff.Kind, diff.Text)
	}
	b.add(fmt.Sprintf("来自 %s.%s · 生产尝试 %d", v.Input.NodeID, v.Input.OutputPort, v.Input.AttemptNo), "SHA-256 "+v.Input.SHA256)
	if v.Text != nil {
		b.add("待审文本", *v.Text)
	} else if v.Input.Modality != "text" {
		b.add("未预览媒体")
	}
	b.add("文件差异 · " + v.Diff.Kind)
	for i, e := range v.Diff.Entries {
		b.option(fmt.Sprintf("%s %s +%d −%d", e.Status, e.Path, e.Additions, e.Deletions), p.focus == i)
	}
	if v.Diff.NextOffset != 0 {
		b.add("N 查看下一页")
	}
	b.add("Tab 切换文件 · Enter 核对差异 · R 返回首页")
}
