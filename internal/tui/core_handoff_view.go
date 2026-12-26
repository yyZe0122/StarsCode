package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func coreHandoffLabel(state string) string {
	return uiLanguage(false).coreHandoffLabel(state)
}

func (l uiLanguage) coreHandoffLabel(state string) string {
	tr := l.text
	switch state {
	case localipc.HandoffPending:
		return tr("等待交接回执", "Awaiting handoff receipt")
	case localipc.HandoffApplied:
		return tr("交接已生效", "Handoff applied")
	case localipc.HandoffUnconfirmed:
		return tr("交接投递未确认", "Delivery unconfirmed")
	default:
		return ""
	}
}

func (l uiLanguage) coreHandoffSelection(s localipc.HandoffSelection) string {
	tr := l.text
	return fmt.Sprintf(tr("%s · %s · 请求 %s · 生效 %s", "%s · %s · requested %s · effective %s"), s.Driver, s.Model, s.RequestedMode, s.Mode)
}

// Group related limits so the action and confirmation stay visible. Never
// infer one capability from another, or from the name of the driver.
func (l uiLanguage) continuityText(v *localipc.HandoffContinuity) string {
	tr := l.text
	if v == nil {
		return tr("交接能力未协商，请按原流程核实", "Handoff capabilities unknown. Verify before sending.")
	}
	var blocked, requiresResume, conditional, allowed []string
	for _, step := range []struct {
		name string
		cap  localipc.Capability
	}{
		{tr("恢复原会话", "resume session"), v.Resume}, {tr("核实原线程进度", "verify thread progress"), v.ProgressProof},
		{tr("接收文字上下文", "receive text context"), v.TextContext}, {tr("确认投递", "confirm delivery"), v.DeliveryReceipt},
		{tr("查回历史", "recall history"), v.ContextRecall}, {tr("接收结构化历史", "receive structured history"), v.StructuredHistory},
	} {
		name := step.name
		switch step.cap.State {
		case "allowed":
			allowed = append(allowed, name)
		case "conditional":
			switch step.cap.Reason {
			case "acp_resume_required":
				requiresResume = append(requiresResume, name)
				continue
			case "progress_verification_required":
				name += tr("（发送前核验）", " (verify before sending)")
			case "recall_registration_required":
				name += tr("（需登记工具）", " (tool registration required)")
			}
			conditional = append(conditional, name)
		default:
			blocked = append(blocked, name)
		}
	}
	var hints []string
	if len(blocked) > 0 {
		hints = append(hints, tr("不可", "Unavailable · ")+strings.Join(blocked, tr("、", ", ")))
	}
	if len(requiresResume) > 0 {
		conditional = append([]string{strings.Join(requiresResume, tr("、", ", ")) + tr("（需程序支持恢复）", " (requires resume support)")}, conditional...)
	}
	if len(conditional) > 0 {
		hints = append(hints, tr("有条件 · ", "Conditional · ")+strings.Join(conditional, tr("，", ", ")))
	}
	if len(allowed) > 0 {
		hints = append(hints, tr("可", "Available · ")+strings.Join(allowed, tr("、", ", ")))
	}
	return strings.Join(hints, "\n")
}

var handoffDisplay = strings.NewReplacer("\t", "⇥", "\r", "␍")

func (m *coreModel) handoffLines(s string) []string {
	return strings.Split(ansi.Hardwrap(cleanCoreText(handoffDisplay.Replace(s)), m.width, true), "\n")
}

func handoffBodyText(body string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return r
		case r < ' ':
			return '␀' + r
		case r == 0x7f:
			return '␡'
		case r >= 0x80 && r <= 0x9f:
			return '�'
		default:
			return r
		}
	}, body)
}

func (m *coreModel) handoffRows(p *coreHandoffPanel) []string {
	tr := m.ui().text
	ready := m.handoffReady(p)
	if p.rows != nil && p.rowsWidth == m.width && p.rowsReady == ready {
		return p.rows
	}
	lines := []string{tr("主任务交接确认", "Confirm main task handoff")}
	if p.unsent {
		lines = append(lines, tr("无法恢复原会话 · 新问题未发送，草稿已保留", "Cannot resume · New question unsent, draft kept"))
	}
	if p.stop != nil {
		lines = append(lines, tr("正在准备交接", "Preparing handoff"))
	}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if p.editor != nil {
		lines = append(lines, fmt.Sprintf(tr("编辑正文 · %d / %d 字节 · Enter 重新准备", "Edit body · %d / %d bytes · Enter prepare again"), len(p.editor.text), driver.MaxHandoffBytes),
			handoffEditorText(*p.editor, m.width))
	} else if result := p.prepared; result != nil {
		lines = append(lines, fmt.Sprintf(tr("原绑定 · 序号 #%d · %s", "Original binding · #%d · %s"), result.Source.Seq, m.ui().coreHandoffSelection(result.Source.Selection)),
			tr("接手方 ", "Recipient ")+m.ui().coreHandoffSelection(result.Target),
			m.ui().continuityText(result.Continuity))
		if fields := p.selection.modelOptions(m.ui()); len(fields) > 0 {
			lines = append(lines, tr("仅本轮 · ", "This turn · ")+strings.Join(fields, " · "))
		}
		if result.Continuity != nil && result.Continuity.ContextRecall.State == "blocked" {
			lines = append(lines, tr("接手方本轮不能查回省略的资料。需要的内容请在发送前选入。", "The recipient cannot retrieve omitted material this turn. Include anything needed before sending."))
		}
		lines = append(lines, fmt.Sprintf(tr("树头 #%d · 确认材料 %d / %d 字节", "Tree head #%d · Review material %d / %d bytes"), result.BaseSeq, result.Bytes, driver.MaxHandoffBytes))
		if !ready {
			lines = append(lines, tr("正在追平树头", "Catching up to tree head"))
		}
		if plan := result.Plan; plan != nil {
			scope := fmt.Sprintf(tr("拟发送 %d 片", "Sending %d excerpts"), len(plan.Sent))
			switch plan.Action {
			case "open":
				lines = append(lines, tr("首次交接 · 新建线程", "First handoff · Create thread"))
			case "resume":
				lines = append(lines, tr("切回原线程 · 只补充变化，发送前再次核实末轮", "Resume original thread · Send changes only, recheck last turn before sending"))
			case "replace":
				v := plan.Import
				scope = fmt.Sprintf(tr("导入范围 %d 片", "Import scope · %d excerpts"), len(v.Refs))
				lines = append(lines, tr("交接暂停 · ", "Handoff paused · ")+m.ui().sharedReason(plan.Reason), tr("压缩方式 · ", "Compression · ")+m.ui().importRoute(v.Mode, v.Model, v.Reason))
				if v.Mode == "model" {
					lines = append(lines, tr("确认后向上列压缩模型发送选定资料，可能另行计费。失败时改用本地精简", "Confirmation sends the selected material to the compression model above and may incur extra charges. Failure falls back to local compression."))
				}
				notice := tr("确认后，接手方将新开后端线程。", "After opening a new backend thread, ")
				if plan.Reason == localipc.CodeResumeUnavailable {
					notice = tr("确认后，", "After confirmation, ")
				}
				lines = append(lines, notice+tr("当前 StarsCode 对话保留。精简后的引文、手写文字和新问题只发给接手方。", "the current StarsCode conversation remains. Only the recipient gets the compressed excerpts, your edits and new question."))
			}
			lines = append(lines, fmt.Sprintf(tr("%s · 排除 %d 片 · 省略 %d 片 · F8 核对出处与选排", "%s · Excluded %d · Omitted %d · F8 sources and selection"), scope, len(plan.Skipped), plan.OmittedCount),
				tr("删改引用块或按 x 排除，签收后对此目标持续排除，按 i 可选回", "Edited or deleted quotes and X exclusions stay excluded for this target after delivery. I to restore."))
			if plan.Import != nil && len(plan.Import.Refs) > 0 {
				lines = append(lines, tr("导入编号 ", "Import IDs ")+strings.Join(plan.Import.Refs, " "))
			}
			if len(plan.Skipped) > 0 {
				lines = append(lines, tr("排除编号 ", "Excluded IDs ")+strings.Join(plan.Skipped, " "))
			}
			if plan.Import != nil {
				lines = append(lines, tr("确认材料 · 预览不会调用压缩模型", "Review material · Preview does not call the compression model"))
			}
		}
		lines = append(lines, handoffBodyText(result.Body))
		// Scrolling or changing the choice must not rewrap a multi-MiB draft.
		p.rows = m.handoffLines(strings.Join(lines, "\n"))
		p.rowsWidth, p.rowsReady = m.width, ready
		return p.rows
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}

// The single-line editor shows a window around the cursor. Keep the full
// text untouched for editing, validation and resubmission.
func handoffEditorText(e coreAnswerEditor, width int) string {
	margin := width * utf8.UTFMax
	start, end := max(0, e.cursor-margin), min(len(e.text), e.cursor+margin)
	for start > 0 && !utf8.RuneStart(e.text[start]) {
		start--
	}
	for end < len(e.text) && !utf8.RuneStart(e.text[end]) {
		end++
	}
	e.text, e.cursor = e.text[start:end], e.cursor-start
	return coreAnswerEditorText(e, width)
}

func (m *coreModel) handoffActions(p *coreHandoffPanel) []string {
	tr := m.ui().text
	if !m.handoffReady(p) {
		return nil
	}
	label := tr("确认交接并发送", "Confirm handoff and send")
	if plan := p.prepared.Plan; plan != nil && plan.Action == "replace" {
		label = tr("继续切换并发送", "Switch and send")
	}
	if p.confirm {
		return m.handoffLines(tr("  取消    › ", "  Cancel    › ") + label)
	}
	return m.handoffLines(tr("› 取消      ", "› Cancel      ") + label)
}

func (m *coreModel) handoffInfoRows(p *coreHandoffInfo) []string {
	tr := m.ui().text
	lines := []string{tr("交接详情 · 轮次 ID ", "Handoff · Turn ID ") + p.turn.RunID}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if record := p.record; record != nil {
		lines = append(lines, m.ui().coreHandoffLabel(record.State),
			fmt.Sprintf(tr("原绑定 · 序号 #%d · %s", "Original binding · #%d · %s"), record.Source.Seq, m.ui().coreHandoffSelection(record.Source.Selection)),
			tr("接手方 ", "Recipient ")+m.ui().coreHandoffSelection(record.Target),
			fmt.Sprintf(tr("生效绑定 · 序号 #%d · %s", "Effective binding · #%d · %s"), record.Effective.Seq, m.ui().coreHandoffSelection(record.Effective.Selection)))
		if record.Reason != "" {
			lines = append(lines, m.ui().sharedReason(record.Reason)+" · "+record.Reason)
		}
		if m.canRetryHandoff(p) {
			lines = append(lines, tr("按 n 重新预览，保留本次问题和删项", "N preview again, retaining the question and exclusions"))
		}
		if v := record.Import; v != nil {
			lines = append(lines, tr("压缩方式 · ", "Compression · ")+m.ui().importRoute(v.Mode, v.Model, ""), tr("压缩结果 · ", "Compression result · ")+m.ui().importResult(v))
			if v.Result != nil {
				lines = append(lines, tr("成品 SHA-256 ", "Result SHA-256 ")+v.Result.SHA256)
			} else if v.Mode == "model" && record.State == localipc.HandoffUnconfirmed {
				lines = append(lines, tr("压缩模型可能已调用并计费", "Compression model may have been called and billed"))
			}
			lines = append(lines, tr("以下为确认材料与后端信息", "Review material and backend details"))
		}
		lines = append(lines,
			tr("生效后端引用 ", "Effective backend reference ")+record.Effective.Selection.BackendRef,
			fmt.Sprintf(tr("树头 #%d · 确认材料 %d 字节", "Tree head #%d · Review material %d bytes"), record.BaseSeq, record.Bytes),
			tr("材料 SHA-256 ", "Material SHA-256 ")+record.SHA256, tr("确认 SHA-256", "Confirmation SHA-256"), record.ConfirmationSHA256,
		)
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}
