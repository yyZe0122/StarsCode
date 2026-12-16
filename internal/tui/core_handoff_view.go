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
		return "交接待投递"
	case localipc.HandoffApplied:
		return "交接已生效"
	case localipc.HandoffUnconfirmed:
		return "交接未确认"
	default:
		return ""
	}
}

func coreHandoffSelection(s localipc.HandoffSelection) string {
	return fmt.Sprintf("%s · %s · 请求 %s · 生效 %s", s.Driver, s.Model, s.RequestedMode, s.Mode)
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
	lines := []string{"根轮交接确认"}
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
		lines = append(lines, "来源 "+coreHandoffSelection(result.Source.Selection),
			"  → "+coreHandoffSelection(result.Target),
			fmt.Sprintf("base_seq %d · %d / %d 字节", result.BaseSeq, result.Bytes, driver.MaxHandoffBytes))
		if !ready {
			lines = append(lines, "正在追平树头")
		}
		if plan := result.Plan; plan != nil {
			scope := fmt.Sprintf("拟发送 %d 片", len(plan.Sent))
			switch plan.Action {
			case "open":
				lines = append(lines, "首次交接 · 新建线程")
			case "resume":
				lines = append(lines, "恢复原线程 · 只补充变化，发送前再次核实末轮")
			case "replace":
				v := plan.Import
				scope = fmt.Sprintf("导入范围 %d 片", len(v.Refs))
				lines = append(lines, "交接暂停 · "+sharedReason(plan.Reason), "压缩方式 · "+importRoute(v.Mode, v.Model, v.Reason))
				if v.Mode == "model" {
					lines = append(lines, "确认后向上列压缩模型发送选定资料，可能另行计费。失败时改用本地压缩")
				}
				lines = append(lines, "手写引文和新问题仅给目标。目标接收压缩成品，原会话保留")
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
	label := "确认并发送"
	if plan := p.prepared.Plan; plan != nil && plan.Action == "replace" {
		label = "压缩并新开会话"
	}
	if p.confirm {
		return m.handoffLines("  放弃    › " + label)
	}
	return m.handoffLines("› 放弃      " + label)
}

func (m *coreModel) handoffInfoRows(p *coreHandoffInfo) []string {
	lines := []string{"交接详情 · " + p.turn.RunID}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if record := p.record; record != nil {
		if record.Reason != "" {
			lines = append(lines, sharedReason(record.Reason)+" · "+record.Reason)
		}
		if m.canRetryHandoff(p) {
			lines = append(lines, "按 n 重新预览，保留本次问题和删项")
		}
		if v := record.Import; v != nil {
			lines = append(lines, "预定方式 · "+importRoute(v.Mode, v.Model, ""), "实际结果 · "+importResult(v))
			if v.Result != nil {
				lines = append(lines, "成品 sha256 "+v.Result.SHA256)
			} else if v.Mode == "model" && record.State == localipc.HandoffUnconfirmed {
				lines = append(lines, "压缩模型可能已调用并计费")
			}
			lines = append(lines, "以下为确认材料与绑定信息")
		}
		lines = append(lines,
			record.State+" · "+coreHandoffLabel(record.State),
			"来源 "+coreHandoffSelection(record.Source.Selection),
			"  → "+coreHandoffSelection(record.Target),
			fmt.Sprintf("effective_binding · seq %d · %s", record.Effective.Seq, coreHandoffSelection(record.Effective.Selection)),
			"backend_ref "+record.Effective.Selection.BackendRef,
			fmt.Sprintf("base_seq %d · %d 字节", record.BaseSeq, record.Bytes),
			"sha256 "+record.SHA256, "confirmation_sha256", record.ConfirmationSHA256,
		)
	}
	return m.handoffLines(strings.Join(lines, "\n"))
}
