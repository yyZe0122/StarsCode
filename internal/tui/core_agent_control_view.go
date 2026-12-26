package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) agentControlHint() string {
	tr := m.ui().text
	n := 0
	for _, a := range m.agentControl.pending {
		if a.workspace == m.cfg.Workspace && (m.work == nil || m.work.agentWrite != a) && (a.step == nil || !a.step.active) {
			n++
		}
	}
	if n != 0 {
		return fmt.Sprintf(tr("F9 待核实 %d", "F9 verify %d"), n)
	}
	if m.agentLostTarget() {
		return tr("F9 失租裁决", "F9 lost lease")
	}
	if m.width < 40 {
		return tr("F9 控制", "F9 controls")
	}
	return tr("F9 运行控制", "F9 run controls")
}

func (m *coreModel) agentInputLabel(label string) string {
	tr := m.ui().text
	if m.root.TreeKind == localipc.TreeKindWorkflow || m.sessionReadOnly() {
		return label
	}
	if m.work != nil && m.work.kind == coreStart && m.work.gen == m.gen {
		return label
	}
	if m.agentStartBlocked() {
		return m.ui().agentVerifyNotice()
	}
	if hint := m.chatMediaHint(); hint != "" {
		if !m.readyToWrite() || m.busy() {
			return hint + tr(" · 仅保留在草稿", " · Draft only")
		}
		return hint + tr(" · Enter 核对发送范围", " · Enter review scope")
	}
	if m.readyToWrite() && !m.busy() && m.initialModelError == "" {
		if m.englishUI() && m.width < 72 {
			return "Enter sends · May incur charges · " + label
		}
		return label + tr(" · Enter 发送给所选模型，可能计费", " · Enter sends to selected model, fees may apply")
	}
	return label
}

func (m *coreModel) agentControlView() tea.View {
	tr := m.ui().text
	p := m.agentControl.panel
	title, note, hints := tr("Agent · 运行控制", "Agent · Run controls"), p.note, tr("E 引导  ↑↓ 选项  R 刷新  V 回执  PgUp/PgDn 滚动  Esc 返回", "E guide  ↑↓ select  R refresh  V receipts  PgUp/PgDn scroll  Esc back")
	switch {
	case !m.client.Negotiated().Supports(localipc.GroupCore):
		note, hints = m.ui().unsupported(), tr("Esc 返回", "Esc back")
	case !p.current(m):
		note, hints = tr("视图或连接已变，请重新打开", "View or connection changed. Reopen this panel."), tr("Esc 返回", "Esc back")
	case m.client.Disconnected():
		note, hints = tr("连接已断开，待核实请求仍锁定", "Disconnected. Unverified requests remain locked."), tr("R 重连  Esc 返回", "R reconnect  Esc back")
	case p.query != nil:
		note, hints = tr("正在核实原目标", "Verifying original target"), tr("Esc 返回", "Esc back")
	case p.manual || p.review != nil:
		title, hints = tr("Agent · 核对范围和风险", "Agent · Review scope and risks"), tr("→ 选择确认  ↑↓ 滚动  Esc 返回", "→ select confirm  ↑↓ scroll  Esc back")
		if p.armed {
			hints = tr("Enter 确认  ← 取消选择  Esc 返回", "Enter confirm  ← deselect  Esc back")
		}
	case p.receipt != nil:
		title, hints = tr("Agent · 原请求回执", "Agent · Original receipt"), tr("R 核实  Tab 切换  V 人工核实  Q 队列  Esc 返回", "R check  Tab switch  V verify manually  Q queue  Esc back")
		if m.work != nil && m.work.agentWrite == p.receipt || p.receipt.step != nil && p.receipt.step.active {
			note, hints = tr("正在提交", "Submitting"), tr("Esc 返回并保留请求", "Esc back, keep request")
		}
	case p.editing:
		title, hints = tr("Agent · 编辑引导", "Agent · Edit guidance"), tr("Enter 核对  Shift+Enter 换行  Ctrl+U 清空  Esc 暂存", "Enter review  Shift+Enter newline  Ctrl+U clear  Esc keep")
	}
	rows, page := m.agentControlRows(p), max(1, m.height-3)
	start := min(p.scroll, max(0, len(rows)-page))
	if len(rows) > page {
		title = fmt.Sprintf("%d/%d · %s", start+1, len(rows), title)
	}
	lines := []string{m.panelTitle(ansi.Truncate(title, m.width, "…"))}
	lines = append(lines, rows[start:min(start+page, len(rows))]...)
	for len(lines) < page+1 {
		lines = append(lines, "")
	}
	lines = append(lines, caution.Render(ansi.Truncate(connectTextLine(note), m.width, "…")), accent.Render(ansi.Truncate(hints, m.width, "…")))
	content := strings.Join(lines[:min(m.height, len(lines))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	v := tea.NewView(content)
	v.AltScreen, v.KeyboardEnhancements.ReportEventTypes = true, true
	return v
}

func (m *coreModel) agentControlRows(p *agentControlPanel) []string {
	tr := m.ui().text
	if !p.current(m) || m.client.Disconnected() {
		return []string{}
	}
	if p.editing {
		g := m.agentControl.drafts[m.agentScope()]
		if g == nil {
			return nil
		}
		return append([]string{connectTextLine(coreAnswerEditorText(g.editor, m.width))}, m.starsWrap(
			fmt.Sprintf(tr("%d / 8192 字节 · %s", "%d / 8192 bytes · %s"), len(g.editor.text), m.ui().agentSteerMode(p.steers.Mode)),
			tr("仅发送引导文字。普通草稿和附件不会一并发送。可能自动续轮并产生额外费用。", "Only guidance text will be sent. The draft and attachments stay here. An automatic follow-up may incur additional charges."))...)
	}
	var lines []string
	if p.receipt != nil || p.review != nil {
		w := p.receipt
		if p.review != nil {
			w = p.review.write
		}
		lines = append(lines, w.label)
		if !w.editsTree() {
			lines = append(lines, tr("项目 ", "Project ")+w.workspace)
		}
		if w.tree == "" {
			lines = append(lines, tr("新建普通会话", "New chat"))
		} else if w.method() == "start_turn" {
			lines = append(lines, tr("树 ", "Tree ")+w.tree, tr("提交前的轮次 ", "Turn before submission ")+w.run)
		} else {
			lines = append(lines, tr("树 ", "Tree ")+w.tree, tr("轮 ", "Turn ")+w.run)
		}
		if w.task != "" {
			lines = append(lines, tr("任务 ", "Task ")+w.task+m.ui().executionSuffix(w.tree, w.task, w.admission))
		}
		if w.item != "" && w.task == "" {
			lines = append(lines, tr("引导 ID ", "Guidance ID ")+w.item)
		}
		if w.head > 0 {
			lines = append(lines, fmt.Sprintf(tr("基准序号 #%d", "Base sequence #%d"), w.head))
		}
		if r := p.review; r != nil {
			lines = append(lines, strings.Split(r.scope, "\n")...)
			switch params := r.params.(type) {
			case localipc.ResolveRootRunParams:
				mark := "☐"
				if p.checked {
					mark = "☑"
				}
				lines = append(lines, tr("F 记为失败 · C 记为已取消", "F mark failed · C mark cancelled"), mark+tr(" 空格 · 已核实进程停止和外部影响", " Space · I verified the process stopped and checked external effects"))
			case localipc.SteerTurnParams:
				lines = append(lines, tr("引导正文", "Guidance"), params.Input)
			}
		} else {
			key := w.receipt.Key()
			lines = append(lines, tr("原实例 ", "Original instance ")+key.OriginInstance, tr("原方法 ", "Original method ")+key.Method, tr("请求 ID ", "Request ID ")+key.RequestID)
			lines = append(lines, w.chatMediaReceiptLines(m.ui())...)
			if !m.canReadAgentReceipt(w) {
				lines = append(lines, tr("缺少原操作权限或临时实例已更换，仍锁定", "Original permissions unavailable or temporary instance changed. Still locked."))
			} else if p.manual {
				lines = append(lines, tr("仅在已逐笔确认此请求的实际结果与外部影响后解锁。不会自动重发、改投或将其记作成功。", "Unlock only after verifying this request’s outcome and external effects. No automatic resend, redirection or assumption of success."))
				if p.restore {
					lines = append(lines, tr("我已核实该笔未发送，保留原稿", "I verified this was never sent. Keep the draft."))
				} else if w.method() == "start_turn" {
					lines = append(lines, tr("不恢复原稿，并清除该笔的本轮选项和附件。保留后续编辑。确证未发送时请返回按 N", "Discard the original draft, turn options and attachments. Keep later edits. If you verified it was never sent, go back and press N."))
				} else if w.method() == localipc.SteerTurn {
					lines = append(lines, tr("不恢复该笔发送的原稿。确证未发送时请返回按 N", "Discard the original draft. If you verified it was never sent, go back and press N."))
				}
			} else {
				lines = append(lines, tr("R 只查原回执 · Tab 切换本项目请求 · V 逐笔人工核实 · Q 返回队列", "R original receipt only · Tab project requests · V verify one · Q queue"))
				if w.method() == localipc.CancelTask {
					lines = append(lines, tr("H 只查原执行记录，不解除回执锁", "H view original execution only. Receipt lock remains."))
				}
				if w.method() == "start_turn" || w.method() == localipc.SteerTurn {
					lines = append(lines, tr("N 已核实未发送，保留原稿", "N verified unsent, keep draft"))
				}
			}
		}
		if p.result != "" {
			lines = append(lines, p.result)
		}
		return m.starsWrap(lines...)
	}
	if p.result != "" {
		lines = append(lines, p.result)
	}
	if e := p.execution; e != nil {
		lines = append(lines, tr("H 核对原执行 · ", "H check original execution · ")+e.task+m.ui().executionSuffix(e.tree, e.task, e.admission))
	}
	if m.agentLostTarget() {
		lines = append(lines, tr("L 人工核对失租轮次，须先核实原进程已停及外部影响", "L review lost lease. First verify process termination and external effects."))
	}
	lines = append(lines, m.agentControlHint()+tr(" · V 查看本项目回执 · R 重新读取", " · V project receipts · R reload"), tr("项目 ", "Project ")+p.workspace)
	v := p.steers
	if v.RunID != "" {
		lines = append(lines, tr("树 ", "Tree ")+p.turn.TreeID, tr("轮 ", "Turn ")+v.RunID,
			fmt.Sprintf(tr("截至 #%d · %s · %s", "Through #%d · %s · %s"), v.HeadSeq, p.selection.Model, m.ui().agentSteerMode(v.Mode)),
			tr("普通草稿仅手动发送。排队文字可在正常结束后合并自动续轮，可能额外计费。", "Chat drafts require manual sending. Queued guidance can start a follow-up after normal completion and may cost extra."))
		if p.canGuide(m) {
			lines = append(lines, tr("E 编辑引导 · G 将普通草稿正文移入引导", "E edit guidance · G move draft text into guidance"))
		}
	}
	if g := m.agentControl.drafts[m.agentScope()]; g != nil && g.editor.text != "" && !m.agentStartBlocked() {
		lines = append(lines, tr("有未提交引导 · D 追加到普通草稿", "Unsent guidance · D append to chat draft"))
	}
	if len(v.Items) > 0 {
		i := v.Items[p.focus]
		lines = append(lines, fmt.Sprintf(tr("↑↓ 选择 · %d/%d（最多显示 16 条） · #%d %s", "↑↓ select · %d/%d (up to 16 shown) · #%d %s"), p.focus+1, len(v.Items), i.QueuedSeq, m.ui().agentSteerState(i, v.Mode)),
			tr("引导 ID ", "Guidance ID ")+i.SteerID)
		if i.TargetRunID != "" {
			lines = append(lines, tr("续轮 ", "Follow-up ")+i.TargetRunID)
		}
		if agentWithdrawable(i) && !m.sessionReadOnly() && p.client.Negotiated().Allows(localipc.WithdrawSteer) {
			lines = append(lines, tr("W 撤回本项", "W withdraw"))
			if agentHeldText(i) != "" {
				lines = append(lines, tr("T 撤回并取回到普通草稿", "T withdraw and return to chat draft"))
			}
		}
		if i.Input != nil && i.Input.State == "recorded" && turnInputAllowed(m.client.Negotiated()) {
			lines = append(lines, i.Input.Text)
		} else {
			lines = append(lines, tr("未记录正文或正文受限", "Text unavailable or restricted"))
		}
	} else if v.RunID != "" {
		lines = append(lines, tr("本轮暂无引导记录", "No guidance for this turn"))
	}
	return m.starsWrap(lines...)
}

func (l uiLanguage) agentSteerMode(mode string) string {
	tr := l.text
	switch mode {
	case "live":
		return tr("引导本轮，来不及送达时排队", "Guide this turn or queue if too late")
	case "queue":
		return tr("排队续轮", "Queue for follow-up")
	}
	return tr("本轮不可引导", "Guidance unavailable this turn")
}

func (l uiLanguage) agentSteerState(i localipc.SteerItem, mode string) string {
	tr := l.text
	switch i.State {
	case "queued":
		if mode == "live" {
			return tr("等待投递", "Waiting for delivery")
		}
		return tr("排队续轮", "Queue for follow-up")
	case "deferred":
		return tr("排队续轮", "Queue for follow-up")
	case "sending":
		return tr("投递中", "Sending")
	case "applied":
		return tr("已送达本轮", "Delivered to this turn")
	case "continued":
		return tr("已送达续轮", "Delivered to follow-up")
	case "withdrawn":
		return tr("已撤回", "Withdrawn")
	case "held":
		return tr("已暂停，不会自动发送", "Paused. No automatic send.")
	}
	return tr("投递结果未知，勿重发", "Delivery unknown. Do not resend.")
}
