package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) canReadAgentReceipt(a *agentWrite) bool {
	if a.receipt.NeedsMedia() {
		// This only enables the explicit read/verification keys. The
		// original grant is checked on the new connection below.
		return m.canDialChatMedia() && m.client.Negotiated().Allows(localipc.GetCommandReceipt)
	}
	return a.receipt.CanCheck(m.client)
}

func (m *coreModel) checkChatMediaReceipt(p *agentControlPanel, a *agentWrite, manual bool) tea.Cmd {
	main, dial, r := p.client, m.cfg.Redial, a.receipt
	kind := "receipt"
	if manual {
		kind = "manualMedia"
	}
	return p.read(m, kind, func(ctx context.Context) (msg agentControlMsg) {
		c, err := main.OpenChatMedia(ctx, dial)
		if err != nil {
			return
		}
		defer c.Close()
		if ctx.Err() != nil || !r.CanCheck(c) || c.Disconnected() || main.Disconnected() {
			return
		}
		msg.mediaGrant = a
		if manual {
			return
		}
		if a.step != nil {
			msg.mediaResult, msg.err = c.CheckChatMedia(ctx, a.step.receipt)
		} else {
			msg.result, msg.err = c.CheckAgentControl(ctx, r)
		}
		return
	})
}

// A read can advance the original draft by one confirmed step. Returning to
// the composer and confirming a new review is required for any further write.
func (m *coreModel) settleChatMediaStep(p *agentControlPanel, a *agentWrite, result coreclient.ChatMediaResult, err error) {
	p.showReceipt(nil)
	switch {
	case err != nil:
		p.note = m.ui().text("该步骤未生效 · ", "Step had no effect · ") + a.step.rejection(err, m.ui())
	case a.method() == localipc.MediaExport:
		p.note = m.ui().text("原另存已确认，未重复写入", "Original export confirmed. No repeat write.")
		p.result = a.step.path + " · SHA-256 " + a.step.export.SHA256
	default:
		a.step.file.accept(result)
		p.note = m.ui().text("已核实该上传步骤，未发轮。返回原草稿后重新核对，不会重做已确认的步骤", "Upload step verified. No turn started. Review the original draft again. Confirmed steps will not be repeated.")
		if a.receipt.Key().OriginInstance != p.client.Negotiated().InstanceID {
			p.note = m.ui().text("原上传步骤已确认，Core 实例已换，请重选附件", "Upload step confirmed. Core changed. Reselect the file.")
		}
	}
	m.selectionNotice(p.note)
}

func (step *chatMediaStep) rejection(err error, l uiLanguage) string {
	if step.file != nil {
		switch coreErrorCode(err) {
		case localipc.CodeInvalidMedia, localipc.CodeInvalidOffset, localipc.CodeMediaNotFound:
			step.file.invalid = true
		}
	}
	return l.chatMediaError(err)
}

func (a *agentWrite) chatMediaReceiptLines(l uiLanguage) []string {
	var lines []string
	if a.receipt.NeedsMedia() {
		lines = append(lines, l.text("R 仅重新协商 media 并查原回执。人工核实确认时只复核授权，均不重发。", "R renegotiates media and checks the original receipt only. Manual verification rechecks permissions only. Neither resends."))
	}
	if step := a.step; step != nil {
		if f := step.file; f != nil {
			lines = append(lines, fmt.Sprintf(l.text("%s · %d 字节 · SHA-256 %s", "%s · %d bytes · SHA-256 %s"), f.meta.MIME, f.meta.Bytes, f.meta.SHA256),
				l.text("上传尚未发轮。人工解锁无法推断媒体编号或偏移，须重选此项。", "Upload did not start a turn. Manual unlock cannot infer a media ID or offset. Reselect this file."))
			if f.uploadID != "" {
				lines = append(lines, l.text("上传编号 ", "Upload ID ")+f.uploadID)
			}
		} else {
			lines = append(lines, l.text("导出目标 ", "Export target ")+step.path, l.text("生成图 ", "Generated image ")+step.export.MediaID, "SHA-256 "+step.export.SHA256,
				l.text("须核实原目标文件、写入情况和摘要。同名文件不能证明写入成功。", "Check the original path, write outcome and digest. A matching name alone does not prove success."))
		}
	}
	if a.chat != nil {
		lines = append(lines, l.text("只核实是否受理本轮。附件暂存状态不能证明发送结果。", "Only turn acceptance is verified. Staging alone cannot establish delivery."))
		for i, f := range a.chat.files {
			lines = append(lines, fmt.Sprintf(l.text("附件 %d · %s · SHA-256 %s", "Attachment %d · %s · SHA-256 %s"), i+1, f.meta.MIME, f.meta.SHA256))
		}
	}
	return lines
}
