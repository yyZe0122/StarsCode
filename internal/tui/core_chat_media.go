package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Media selections are memory-only and never enter the text draft maps. A
// completed upload belongs to the original instance and workspace/tree pair.
type coreChatMedia struct {
	drafts map[agentScope]*chatMediaDraft
	panel  *chatMediaPanel
}

type chatMediaDraft struct {
	files             []*chatMediaFile
	draw, video, skip bool
}

func (d *chatMediaDraft) needsMedia() bool { return len(d.files) != 0 || d.draw || d.video }

func (d *chatMediaDraft) progress(l uiLanguage) string {
	done := 0
	partial := false
	for _, f := range d.files {
		if f.invalid {
			continue
		}
		if f.mediaID != "" {
			done++
		} else if f.uploadID != "" {
			partial = true
		}
	}
	if partial {
		return fmt.Sprintf(l.text("已暂存 %d/%d · 另有未完分片", "Staged %d/%d · Chunks pending"), done, len(d.files))
	}
	if done != 0 {
		return fmt.Sprintf(l.text("已暂存 %d/%d", "Staged %d/%d"), done, len(d.files))
	}
	return fmt.Sprintf(l.text("附件 %d", "Attachments %d"), len(d.files))
}

func (m *coreModel) chatMediaDraft() *chatMediaDraft { return m.chatMedia.drafts[m.agentScope()] }

func (m *coreModel) hasChatAttachments() bool {
	d := m.chatMediaDraft()
	return d != nil && len(d.files) != 0
}

func (m *coreModel) chatMediaHint() string {
	d := m.chatMediaDraft()
	if d == nil {
		return ""
	}
	var options []string
	if len(d.files) > 0 {
		options = append(options, d.progress(m.ui()))
	}
	if d.draw {
		options = append(options, m.ui().text("按需绘图", "Drawing"))
	}
	if d.video {
		options = append(options, m.ui().text("历史视频", "Video history"))
	}
	if d.skip {
		options = append(options, m.ui().text("跳过旧附件", "Skip old media"))
	}
	return strings.Join(options, " · ") + m.ui().text(" · F1 媒体", " · F1 Media")
}

func (m *coreModel) saveChatMedia(p *chatMediaPanel) {
	if !p.draft.needsMedia() && !p.draft.skip {
		delete(m.chatMedia.drafts, p.scope)
		return
	}
	if m.chatMedia.drafts == nil {
		m.chatMedia.drafts = make(map[agentScope]*chatMediaDraft)
	}
	m.chatMedia.drafts[p.scope] = p.draft
}

func (m *coreModel) consumeChatMedia(a *agentWrite) {
	if a.chat != nil && m.chatMedia.drafts[a.agentScope] == a.chat {
		delete(m.chatMedia.drafts, a.agentScope)
	}
}

type chatMediaPanel struct {
	lang          uiLanguage
	scope         agentScope
	turn          coreRunView
	head          int64
	binding       coreRootBinding
	main, media   *coreclient.Client
	draft         *chatMediaDraft
	query         *chatMediaQuery
	page, note    string
	scroll, focus int
	editor        coreAnswerEditor
	armed         bool

	send    *chatMediaTurn
	outputs []chatMediaOutput
	before  int64
	path    string
}

type chatMediaQuery struct {
	stop  context.CancelFunc
	label string
	write *agentWrite
}

type chatMediaMsg struct {
	query        *chatMediaQuery
	opened, lost *coreclient.Client
	err          error
	failedFile   int // One-based position of a rejected staged object.
	result       coreclient.ChatMediaResult
	apply        func(*coreModel, *chatMediaPanel) tea.Cmd
}

const chatMediaUnavailable = "普通媒体需持久 Core 和同一实例的 media 专用连接"

func (m *coreModel) canDialChatMedia() bool {
	h := m.client.Negotiated()
	return m.cfg.Persistent && m.cfg.Redial != nil && !m.client.Disconnected() &&
		h.Mode == localipc.ModePersistent && h.Supports(localipc.GroupCore)
}

func (m *coreModel) openChatMedia() tea.Cmd {
	switch {
	case !m.canDialChatMedia():
		m.selectionNotice(m.ui().text(chatMediaUnavailable, "Media requires persistent Core and a separate media connection to the same instance."))
	case m.root.TreeKind == localipc.TreeKindWorkflow:
		m.selectionNotice(m.ui().starsReadOnly())
	case m.sessionReadOnly():
		m.selectionNotice(m.sessionReadOnlyReason())
	case m.agentStartBlocked():
		m.selectionNotice(m.ui().agentVerifyNotice())
	case !m.readyToWrite() || m.draftKey != m.root.TreeID:
		m.selectionNotice(m.ui().text("请等待会话同步后再管理媒体", "Wait for the session to sync before managing media."))
	default:
		m.newChatMediaPanel()
	}
	return nil
}

func (m *coreModel) newChatMediaPanel() *chatMediaPanel {
	m.setPanel(coreNoPanel)
	p := &chatMediaPanel{lang: m.ui(), scope: m.agentScope(), turn: m.turnView(), head: m.root.HeadSeq,
		binding: m.binding, main: m.client, draft: m.chatMediaDraft(), page: "draft"}
	if p.draft == nil {
		p.draft = &chatMediaDraft{}
	}
	m.chatMedia.panel = p
	return p
}

func (p *chatMediaPanel) current(m *coreModel) bool {
	if p != m.chatMedia.panel || p.page == "expired" || p.main != m.client || !m.canDialChatMedia() ||
		p.scope != m.agentScope() || p.turn != m.turnView() || p.turn.TreeID != m.draftKey ||
		!m.readyToWrite() || m.sessionReadOnly() || m.root.TreeKind == localipc.TreeKindWorkflow ||
		(p.query == nil || p.query.write == nil) && m.agentStartBlocked() ||
		p.media != nil && p.media.Disconnected() {
		return false
	}
	if p.send == nil && p.media == nil && (p.page == "draft" || p.page == "add") {
		return true
	}
	if p.head != m.root.HeadSeq || p.binding != m.binding ||
		p.scope.tree != "" && (!m.handoffBoundary() || m.root.Selection != p.binding.selection || m.root.HandoffState != p.binding.handoffState) {
		return false
	}
	return p.send == nil || p.draft == m.chatMediaDraft() && p.send.selection == m.selections[p.scope.tree] &&
		p.send.params.Input == m.input.Value() && !m.busy() && m.pendingHandoffs[p.scope.tree] == nil &&
		m.chatMediaTurnProblem(p.send.selection) == ""
}

func (p *chatMediaPanel) release() {
	if p.query != nil {
		p.query.stop()
		p.query = nil
	}
	if p.media != nil {
		_ = p.media.Close()
		p.media = nil
	}
	p.outputs, p.send = nil, nil
	p.editor, p.armed, p.path = coreAnswerEditor{}, false, ""
	p.before, p.focus, p.scroll = 0, 0, 0
}

func (m *coreModel) closeChatMedia() {
	if p := m.chatMedia.panel; p != nil {
		p.release()
		m.chatMedia.panel = nil
	}
}

// Keep the expired panel modal so a pending Enter cannot reach the composer.
func (m *coreModel) syncChatMedia() {
	if p := m.chatMedia.panel; p != nil && p.page != "expired" && !p.current(m) {
		p.note = m.ui().text("目标、连接或授权已变 · Esc 返回，F9 核实在途请求", "Target, connection or permissions changed · Esc back, F9 verify requests")
		if p.query != nil && p.query.write != nil {
			p.note = m.ui().text("后续步骤已停止 · 当前写入须在原项目按 F9 核实，勿重复提交", "Further steps stopped · Verify the write in its original project with F9. Do not resubmit.")
		}
		p.release()
		p.page = "expired"
	}
}

func (p *chatMediaPanel) run(m *coreModel, label string, write *agentWrite, fn func(context.Context) chatMediaMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(m.ctx, 30*time.Second)
	q := &chatMediaQuery{stop: stop, label: label, write: write}
	p.query, p.armed, p.note = q, false, ""
	return func() tea.Msg {
		defer stop()
		if ctx.Err() != nil && write == nil {
			return chatMediaMsg{query: q, err: ctx.Err()}
		}
		msg := fn(ctx)
		if write == nil && msg.err == nil && ctx.Err() != nil {
			msg.err = ctx.Err()
		}
		if msg.opened != nil && msg.err != nil {
			_ = msg.opened.Close()
			msg.opened = nil
		}
		msg.query = q
		return msg
	}
}

func (p *chatMediaPanel) failure(note string) {
	if p.send != nil {
		if len(p.draft.files) > 0 {
			note = p.draft.progress(p.lang) + " · " + note
		}
		note = p.lang.text("未发轮 · ", "Turn not started · ") + note
	}
	p.release()
	p.page, p.note = "draft", note
}

func (m *coreModel) receiveChatMedia(msg chatMediaMsg) tea.Cmd {
	p := m.chatMedia.panel
	if msg.lost != nil {
		m.syncChatMedia()
		return nil
	}
	q := msg.query
	if q == nil {
		return nil
	}
	if q.write != nil {
		q.write.step.active = false
	}
	if p == nil || p.query != q || !p.current(m) {
		if msg.opened != nil {
			_ = msg.opened.Close()
		}
		m.syncChatMedia()
		return nil
	}
	p.query = nil
	if q.write != nil {
		return m.finishChatMediaStep(p, q.write, msg)
	}
	if msg.err != nil {
		note := m.ui().chatMediaError(msg.err)
		if msg.failedFile != 0 {
			note = fmt.Sprintf(m.ui().text("附件 %d · %s", "Attachment %d · %s"), msg.failedFile, note)
			if coreErrorCode(msg.err) == localipc.CodeMediaNotFound {
				p.draft.files[msg.failedFile-1].invalid = true
			}
		}
		p.failure(note)
		return nil
	}
	var watch tea.Cmd
	if c := msg.opened; c != nil {
		p.media = c
		if c.Disconnected() {
			m.syncChatMedia()
			return nil
		}
		watch = func() tea.Msg {
			<-c.Done()
			return chatMediaMsg{lost: c}
		}
	}
	return tea.Batch(watch, msg.apply(m, p))
}

func (l uiLanguage) chatMediaError(err error) string {
	switch code := coreErrorCode(err); code {
	case localipc.CodeInvalidMedia, localipc.CodeInvalidOffset, localipc.CodeMediaNotFound:
		return l.text("原件无效、已过期或归属不符，请移除后重选 · ", "Invalid, expired or mismatched file. Remove and reselect · ") + code
	case localipc.CodeMediaQuotaExceeded:
		return l.text("暂存已满，请减少附件或等待未认领项过期", "Staging full. Remove files or wait for unused uploads to expire.")
	case localipc.CodeExportConflict:
		return l.text("文件已存在，请另选名称", "File exists. Choose another name.")
	case localipc.CodeInvalidPath, localipc.CodePermissionDenied:
		return l.text("请检查项目内已有目录、目标名称及写入权限", "Check the project directory, file name and write permissions.")
	case localipc.CodeConfigConflict, localipc.CodeBindingMismatch, localipc.CodeHeadConflict:
		return l.text("配置或会话绑定已变化，请刷新后重新核对", "Configuration or binding changed. Refresh and review.")
	case localipc.CodeUnsupportedCommand:
		return l.text("未取得所需权限或 Core 不支持本次媒体操作", "Missing permissions or unsupported media operation.")
	case localipc.CodeInstanceChanged:
		return l.text("实例或协商能力已变化，未继续操作", "Instance or capabilities changed. Operation stopped.")
	case localipc.CodeCancelled:
		return l.text("本步未提交，请核实连接和原目标", "Step not submitted. Verify connection and original target.")
	case localipc.CodeModalityUnsupported:
		return l.text("目标不支持该媒体，请检查模型、角色和历史媒体", "Unsupported media. Check the model, role and history.")
	case "":
		return l.text("未能核实媒体或目标，请检查文件和连接", "Cannot verify media or target. Check files and connection.")
	default:
		return l.text("媒体操作失败 · ", "Media operation failed · ") + code
	}
}
