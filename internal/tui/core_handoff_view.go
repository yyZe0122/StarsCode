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
	switch state {
	case localipc.HandoffPending:
		return "等待交接回执"
	case localipc.HandoffApplied:
		return "交接已生效"
	case localipc.HandoffUnconfirmed:
		return "交接投递未确认"
	default:
		return ""
	}
}

func coreHandoffSelection(s localipc.HandoffSelection) string {
	return fmt.Sprintf("%s · %s · 请求 %s · 生效 %s", s.Driver, s.Model, s.RequestedMode, s.Mode)
}

// Group related limits so the action and confirmation stay visible. Never
// infer one capability from another, or from the name of the driver.
func continuityText(v *localipc.HandoffContinuity) string {
	if v == nil {
		return "交接能力未协商，请按原流程核实"
	}
	var blocked, requiresResume, conditional, allowed []string
	for _, step := range []struct {
		name string
		cap  localipc.Capability
	}{
		{"恢复原会话", v.Resume}, {"核实原线程进度", v.ProgressProof},
		{"接收文字上下文", v.TextContext}, {"确认投递", v.DeliveryReceipt},
		{"查回历史", v.ContextRecall}, {"接收结构化历史", v.StructuredHistory},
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
				name += "（发送前核验）"
			case "recall_registration_required":
				name += "（需登记工具）"
			}
			conditional = append(conditional, name)
		default:
			blocked = append(blocked, name)
		}
	}
	var hints []string
	if len(blocked) > 0 {
		hints = append(hints, "不可"+strings.Join(blocked, "、"))
	}
	if len(requiresResume) > 0 {
		conditional = append([]string{strings.Join(requiresResume, "、") + "（需程序支持恢复）"}, conditional...)
	}
	if len(conditional) > 0 {
		hints = append(hints, "有条件 · "+strings.Join(conditional, "，"))
	}
	if len(allowed) > 0 {
		hints = append(hints, "可"+strings.Join(allowed, "、"))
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
	ready := m.handoffReady(p)
	if p.rows != nil && p.rowsWidth == m.width && p.rowsReady == ready {
		return p.rows
	}
	lines := []string{"主任务交接确认"}
	if p.unsent {
		lines = append(lines, "无法恢复原会话 · 新问题未发送，草稿已保留")
	}
	if p.stop != nil {
		lines = append(lines, "正在准备交接")
	}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if p.editor != nil {
		lines = append(lines, fmt.Sprintf("编辑正文 · %d / %d 字节 · Enter 重新准备", len(p.editor.text), driver.MaxHandoffBytes),
			handoffEditorText(*p.editor, m.width))
	} else if result := p.prepared; result != nil {
		lines = append(lines, fmt.Sprintf("原绑定 · 序号 #%d · %s", result.Source.Seq, coreHandoffSelection(result.Source.Selection)),
			"接手方 "+coreHandoffSelection(result.Target),
			continuityText(result.Continuity))
		if result.Continuity != nil && result.Continuity.ContextRecall.State == "blocked" {
			lines = append(lines, "接手方本轮不能查回省略的资料。需要的内容请在发送前选入。")
		}
		lines = append(lines, fmt.Sprintf("树头 #%d · 确认材料 %d / %d 字节", result.BaseSeq, result.Bytes, driver.MaxHandoffBytes))
		if !ready {
			lines = append(lines, "正在追平树头")
		}
		if plan := result.Plan; plan != nil {
			scope := fmt.Sprintf("拟发送 %d 片", len(plan.Sent))
			switch plan.Action {
			case "open":
				lines = append(lines, "首次交接 · 新建线程")
			case "resume":
				lines = append(lines, "切回原线程 · 只补充变化，发送前再次核实末轮")
			case "replace":
				v := plan.Import
				scope = fmt.Sprintf("导入范围 %d 片", len(v.Refs))
				lines = append(lines, "交接暂停 · "+sharedReason(plan.Reason), "压缩方式 · "+importRoute(v.Mode, v.Model, v.Reason))
				if v.Mode == "model" {
					lines = append(lines, "确认后向上列压缩模型发送选定资料，可能另行计费。失败时改用本地精简")
				}
				notice := "确认后，接手方将新开后端线程。"
				if plan.Reason == localipc.CodeResumeUnavailable {
					notice = "确认后，"
				}
				lines = append(lines, notice+"当前 StarsCode 对话保留。精简后的引文、手写文字和新问题只发给接手方。")
			}
			lines = append(lines, fmt.Sprintf("%s · 排除 %d 片 · 省略 %d 片 · F8 核对出处与选排", scope, len(plan.Skipped), plan.OmittedCount),
				"删改引用块或按 x 排除，签收后对此目标持续排除，按 i 可选回")
			if plan.Import != nil && len(plan.Import.Refs) > 0 {
				lines = append(lines, "导入编号 "+strings.Join(plan.Import.Refs, " "))
			}
			if len(plan.Skipped) > 0 {
				lines = append(lines, "排除编号 "+strings.Join(plan.Skipped, " "))
			}
			if plan.Import != nil {
				lines = append(lines, "确认材料 · 预览不会调用压缩模型")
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
	if !m.handoffReady(p) {
		return nil
	}
	label := "确认交接并发送"
	if plan := p.prepared.Plan; plan != nil && plan.Action == "replace" {
		label = "继续切换并发送"
	}
	if p.confirm {
		return m.handoffLines("  取消    › " + label)
	}
	return m.handoffLines("› 取消      " + label)
}

func (m *coreModel) handoffInfoRows(p *coreHandoffInfo) []string {
	lines := []string{"交接详情 · 轮次 ID " + p.turn.RunID}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if record := p.record; record != nil {
		lines = append(lines, coreHandoffLabel(record.State),
			fmt.Sprintf("原绑定 · 序号 #%d · %s", record.Source.Seq, coreHandoffSelection(record.Source.Selection)),
			"接手方 "+coreHandoffSelection(record.Target),
			fmt.Sprintf("生效绑定 · 序号 #%d · %s", record.Effective.Seq, coreHandoffSelection(record.Effective.Selection)))
		if record.Reason != "" {
			lines = append(lines, sharedReason(record.Reason)+" · "+record.Reason)
		}
		if m.canRetryHandoff(p) {
			lines = append(lines, "按 n 重新预览，保留本次问题和删项")
		}
		if v := record.Import; v != nil {
			lines = append(lines, "压缩方式 · "+importRoute(v.Mode, v.Model, ""), "压缩结果 · "+importResult(v))
			if v.Result != nil {
				lines = append(lines, "成品 SHA-256 "+v.Result.SHA256)
			} else if v.Mode == "model" && record.State == localipc.HandoffUnconfirmed {
				lines = append(lines, "压缩模型可能已调用并计费")
			}
			lines = append(lines, "以下为确认材料与后端信息")
		}
		lines = append(lines,
			"生效后端引用 "+record.Effective.Selection.BackendRef,
			fmt.Sprintf("树头 #%d · 确认材料 %d 字节", record.BaseSeq, record.Bytes),
			"材料 SHA-256 "+record.SHA256, "确认 SHA-256", record.ConfirmationSHA256,
		)
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}
