package tui

import (
	"fmt"
	"slices"
	"strings"
)

func (m *coreModel) sharedRows(p *coreSharedPanel) []string {
	lines := []string{fmt.Sprintf("共享资料 · 树头 %d · 第 %d 页", p.params.HeadSeq, len(p.previous)+1)}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if p.edit != "" {
		label := map[string]string{
			"run": "轮次 ID · ↑↓ 选择当前或已加载的轮次，也可精确输入", "path": "工作区相对路径", "keyword": "关键词",
			"pin": "固定为优先资料，不代表已确认", "unpin": "取消固定", "confirm": "将此来源确认为决定",
			"correct": "用以下完整正文替代此来源的所有分片", "withdraw": "永久撤回整个来源，无法恢复，也无法抹去外部副本",
			"exclude": "在整条对话内排除此来源，按 s 可恢复", "restore": "恢复此来源的全树共享资格",
		}[p.edit]
		lines = append(lines, label)
		if p.editor != nil {
			lines = append(lines, coreAnswerEditorText(*p.editor, m.width))
		}
		if p.edit == "run" || p.edit == "path" || p.edit == "keyword" {
			return m.handoffLines(strings.Join(lines, "\n"))
		}
		lines = append(lines, "操作影响整个来源，确认后需重新预览")
	}
	q := p.params
	if q.Target != nil {
		lines = append(lines, fmt.Sprintf("接手方 %s · %s · %s · 已选 %d / 排除 %d", q.Target.Driver, q.Target.Model, q.Target.Action, len(p.choices.Include), len(p.choices.Exclude)))
	}
	if q.RunID != "" || q.Path != "" || q.Keyword != "" {
		lines = append(lines, fmt.Sprintf("轮次 ID %s · 路径 %s · 关键词 %s", q.RunID, answerLine.Replace(q.Path), answerLine.Replace(q.Keyword)))
	}
	switch {
	case p.stop != nil:
		lines = append(lines, "正在读取获准摘录")
	case len(p.page.Items) == 0:
		lines = append(lines, "无可显示的资料")
	default:
		item := p.page.Items[p.index]
		kind := map[string]string{
			"input": "用户要求", "steer": "引导", "reply": "历史发言", "tool": "工具证据", "child": "子任务结果",
		}[item.Kind]
		state := map[string]string{"known": "目标已知", "excluded": "已排除", "eligible": "可选"}[item.State]
		if q.Target != nil {
			plan := m.handoff.prepared.Plan
			switch {
			case slices.Contains(p.choices.Exclude, item.Ref):
				state += " · 本次排除"
			case slices.Contains(p.choices.Include, item.Ref):
				state += " · 本次选入"
			case slices.Contains(plan.Sent, item.Ref):
				state += " · 拟发送"
			case plan.Import != nil && slices.Contains(plan.Import.Refs, item.Ref):
				state += " · 拟压缩导入"
			case slices.Contains(plan.Skipped, item.Ref):
				state += " · 已删改或排除"
			case item.State == "eligible":
				state += " · 预览未纳入，可点选后重备"
			}
		}
		if item.State != "excluded" && item.Pinned {
			state += " · 已固定"
		}
		if item.State != "excluded" && item.Confirmed {
			state += " · 已确认"
		}
		lines = append(lines, fmt.Sprintf("%d/%d · %s · %s · %s", p.index+1, len(p.page.Items), item.Ref, kind, state),
			"轮次 ID "+item.RunID, taskName(q.TreeID, item.TaskID)+executionSuffix(q.TreeID, item.TaskID, item.AdmissionSeq),
			"任务 ID "+item.TaskID)
		if item.State == "excluded" {
			lines = append(lines, "内容已隐藏 · s 恢复全树资格，预览中 i 仅选回目标排除项")
		} else {
			if item.Path != "" {
				lines = append(lines, "路径 "+item.Path)
			}
			lines = append(lines, handoffBodyText(item.Excerpt))
		}
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}

func (m *coreModel) sharedActions(p *coreSharedPanel) []string {
	if p.edit != "" || p.stop != nil {
		return nil
	}
	lines := "p 固定/取消 · c 确认决定 · e 更正 · w 永久撤回 · b 全树排除 · s 恢复"
	if p.params.Target != nil {
		lines += "\ni 选入/选回 · x 签收后对此目标持续排除 · d 撤销点选 · Enter 重备"
		if m.handoff.edited {
			lines += "\n选排后重备将重新生成正文，保留删项，不保留手写文字"
		}
	}
	return m.handoffLines(lines)
}

func (m *coreModel) sharedHints(p *coreSharedPanel) string {
	switch p.edit {
	case "run", "path", "keyword":
		return "Enter 筛选 · Ctrl+U 清空 · Esc 返回"
	case "correct":
		return "Enter 确认更正 · Shift+Enter 换行 · Ctrl+U 清空 · Esc 取消"
	case "":
		return "↑↓ 切条 · ←→ 翻页 · r 轮次 · f 路径 · k 关键词 · PgUp/PgDn 滚动 · Esc 返回"
	}
	return "Enter 确认修改 · Esc 取消"
}
