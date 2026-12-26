package tui

import (
	"fmt"
	"slices"
	"strings"
)

func (m *coreModel) sharedRows(p *coreSharedPanel) []string {
	tr := m.ui().text
	lines := []string{fmt.Sprintf(tr("共享资料 · 树头 %d · 第 %d 页", "Shared context · Head %d · Page %d"), p.params.HeadSeq, len(p.previous)+1)}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if p.edit != "" {
		label := map[string]string{
			"run": tr("轮次 ID · ↑↓ 选择当前或已加载的轮次，也可精确输入", "Turn ID · ↑↓ choose current or loaded turn, or type the exact ID"), "path": tr("工作区相对路径", "Workspace-relative path"), "keyword": tr("关键词", "Keyword"),
			"pin": tr("固定为优先资料，不代表已确认", "Pin as priority material. This does not confirm it."), "unpin": tr("取消固定", "Unpin"), "confirm": tr("将此来源确认为决定", "Confirm this source as a decision"),
			"correct": tr("用以下完整正文替代此来源的所有分片", "Replace all excerpts of this source with the text below"), "withdraw": tr("永久撤回整个来源，无法恢复，也无法抹去外部副本", "Permanently withdraw the entire source. This cannot be undone or erase external copies."),
			"exclude": tr("在整条对话内排除此来源，按 s 可恢复", "Exclude this source from the whole conversation. S restores it."), "restore": tr("恢复此来源的全树共享资格", "Restore this source for sharing across the tree"),
		}[p.edit]
		lines = append(lines, label)
		if p.editor != nil {
			lines = append(lines, coreAnswerEditorText(*p.editor, m.width))
		}
		if p.edit == "run" || p.edit == "path" || p.edit == "keyword" {
			return m.handoffLines(strings.Join(lines, "\n"))
		}
		lines = append(lines, tr("操作影响整个来源，确认后需重新预览", "Applies to the entire source. Preview again after confirmation."))
	}
	q := p.params
	if q.Target != nil {
		lines = append(lines, fmt.Sprintf(tr("接手方 %s · %s · %s · 已选 %d / 排除 %d", "Recipient %s · %s · %s · Included %d / excluded %d"), q.Target.Driver, q.Target.Model, q.Target.Action, len(p.choices.Include), len(p.choices.Exclude)))
	}
	if q.RunID != "" || q.Path != "" || q.Keyword != "" {
		lines = append(lines, fmt.Sprintf(tr("轮次 ID %s · 路径 %s · 关键词 %s", "Turn ID %s · Path %s · Keyword %s"), q.RunID, answerLine.Replace(q.Path), answerLine.Replace(q.Keyword)))
	}
	switch {
	case p.stop != nil:
		lines = append(lines, tr("正在读取获准摘录", "Loading authorized excerpts"))
	case len(p.page.Items) == 0:
		lines = append(lines, tr("无可显示的资料", "No material available"))
	default:
		item := p.page.Items[p.index]
		kind := map[string]string{
			"input": tr("用户要求", "User request"), "steer": tr("引导", "Guidance"), "reply": tr("历史发言", "History"), "tool": tr("工具证据", "Tool evidence"), "child": tr("子任务结果", "Subtask result"),
		}[item.Kind]
		state := map[string]string{"known": tr("目标已知", "Known to target"), "excluded": tr("已排除", "Excluded"), "eligible": tr("可选", "Eligible")}[item.State]
		if q.Target != nil {
			plan := m.handoff.prepared.Plan
			switch {
			case slices.Contains(p.choices.Exclude, item.Ref):
				state += tr(" · 本次排除", " · Exclude this time")
			case slices.Contains(p.choices.Include, item.Ref):
				state += tr(" · 本次选入", " · Include this time")
			case slices.Contains(plan.Sent, item.Ref):
				state += tr(" · 拟发送", " · Will send")
			case plan.Import != nil && slices.Contains(plan.Import.Refs, item.Ref):
				state += tr(" · 拟压缩导入", " · Will compress and import")
			case slices.Contains(plan.Skipped, item.Ref):
				state += tr(" · 已删改或排除", " · Edited or excluded")
			case item.State == "eligible":
				state += tr(" · 预览未纳入，可点选后重备", " · Outside preview. Select and prepare again.")
			}
		}
		if item.State != "excluded" && item.Pinned {
			state += tr(" · 已固定", " · Pinned")
		}
		if item.State != "excluded" && item.Confirmed {
			state += tr(" · 已确认", " · Confirmed")
		}
		lines = append(lines, fmt.Sprintf("%d/%d · %s · %s · %s", p.index+1, len(p.page.Items), item.Ref, kind, state),
			tr("轮次 ID ", "Turn ID ")+item.RunID, m.ui().taskName(q.TreeID, item.TaskID)+m.ui().executionSuffix(q.TreeID, item.TaskID, item.AdmissionSeq),
			tr("任务 ID ", "Task ID ")+item.TaskID)
		if item.State == "excluded" {
			lines = append(lines, tr("内容已隐藏 · s 恢复全树资格，预览中 i 仅选回目标排除项", "Hidden · S restore tree eligibility. I in preview restores target exclusions only."))
		} else {
			if item.Path != "" {
				lines = append(lines, tr("路径 ", "Path ")+item.Path)
			}
			lines = append(lines, handoffBodyText(item.Excerpt))
		}
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}

func (m *coreModel) sharedActions(p *coreSharedPanel) []string {
	tr := m.ui().text
	if p.edit != "" || p.stop != nil {
		return nil
	}
	lines := tr("p 固定/取消 · c 确认决定 · e 更正 · w 永久撤回 · b 全树排除 · s 恢复", "P pin/unpin · C confirm decision · E correct · W withdraw forever · B exclude tree · S restore")
	if p.params.Target != nil {
		lines += tr("\ni 选入/选回 · x 签收后对此目标持续排除 · d 撤销点选 · Enter 重备", "\nI include/restore · X exclude for this target after delivery · D clear choice · Enter prepare again")
		if m.handoff.edited {
			lines += tr("\n选排后重备将重新生成正文，保留删项，不保留手写文字", "\nRebuilding keeps exclusions and discards handwritten edits.")
		}
	}
	return m.handoffLines(lines)
}

func (m *coreModel) sharedHints(p *coreSharedPanel) string {
	tr := m.ui().text
	switch p.edit {
	case "run", "path", "keyword":
		return tr("Enter 筛选 · Ctrl+U 清空 · Esc 返回", "Enter filter · Ctrl+U clear · Esc back")
	case "correct":
		return tr("Enter 确认更正 · Shift+Enter 换行 · Ctrl+U 清空 · Esc 取消", "Enter confirm correction · Shift+Enter newline · Ctrl+U clear · Esc cancel")
	case "":
		return tr("↑↓ 切条 · ←→ 翻页 · r 轮次 · f 路径 · k 关键词 · PgUp/PgDn 滚动 · Esc 返回", "↑↓ item · ←→ page · R turn · F path · K keyword · PgUp/PgDn scroll · Esc back")
	}
	return tr("Enter 确认修改 · Esc 取消", "Enter confirm change · Esc cancel")
}
