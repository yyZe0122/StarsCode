package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type chatMediaTurn struct {
	params    localipc.StartTurnParams
	selection coreTurnSelection
	target    chatMediaTarget
	index     int
	data      []byte
}

func (m *coreModel) reviewChatMediaTurn(params localipc.StartTurnParams, s coreTurnSelection) tea.Cmd {
	d := m.chatMediaDraft()
	switch {
	case params.Handoff != nil || params.ProfileRef != nil || params.HasAttachments() || params.SkipHistoryMedia != nil:
		m.selectionNotice(m.ui().text("本轮已有其他媒体、模板或交接参数，未提交", "Other media, template or handoff options conflict. Nothing submitted."))
	case !m.client.Negotiated().Allows(localipc.ConfigGet):
		m.selectionNotice(m.ui().text("需要 profiles 权限核实本次接收方和修订", "The profiles permission is required to check the recipient and revision."))
	case len(params.Input) > localipc.MaxInputBytes || !utf8.ValidString(params.Input) || len(d.files) == 0 && strings.TrimSpace(params.Input) == "":
		m.selectionNotice(m.ui().text("请输入有效正文或附加文件，正文最多 1 MiB", "Enter valid text (up to 1 MiB) or attach a file."))
	case params.Input != m.input.Value() || s != m.selections[m.draftKey] || m.chatMediaTurnProblem(s) != "":
		m.selectionNotice(m.ui().text("绑定、附件或草稿已变，未提交。请在 F1 媒体核对", "Binding, attachment or draft changed. Nothing submitted. Check F1 → Media."))
	default:
		if d.skip {
			params.SkipHistoryMedia = new(true)
		}
		p := m.newChatMediaPanel()
		p.page, p.send = "review", &chatMediaTurn{params: params, selection: s}
		return p.checkTurn(m, "review")
	}
	return nil
}

// Recheck before staging and again immediately before submission. Only
// confirmation permits opening a connection with the media group.
func (p *chatMediaPanel) checkTurn(m *coreModel, stage string) tea.Cmd {
	main, dial, root, lang := p.main, m.cfg.Redial, p.root(), m.ui()
	params, s, want := p.send.params, p.send.selection, p.send.target
	client, need, draw := p.media, p.draft.needsMedia(), p.draft.draw
	checkCatalog := s.checksCatalog() || s.systemPrompt != nil && s.model == nil && p.scope.tree == ""
	var files []chatMediaFile
	for _, f := range p.draft.files {
		files = append(files, *f)
	}
	return p.run(m, m.ui().text("核对模型、附件和原会话", "Checking model, attachments and original session"), nil, func(ctx context.Context) (msg chatMediaMsg) {
		c := main
		if stage == "confirm" && need {
			msg.opened, msg.err = main.OpenChatMedia(ctx, dial)
			if msg.err != nil {
				return
			}
			c = msg.opened
		} else if client != nil {
			c = client
		}
		var data coreModelData
		if checkCatalog {
			data = lang.readTurnModels(ctx, c)
			if data.problem != "" {
				msg.err = localipc.Error{Code: localipc.CodeConfigConflict}
				return
			}
		}
		var key string
		if stage != "review" {
			for i, f := range files {
				if f.mediaID == "" && stage == "confirm" {
					continue
				}
				if stage == "confirm" {
					if _, msg.err = f.read(); msg.err != nil {
						msg.failedFile = i + 1
						return
					}
				}
				key, msg.err = f.stat(ctx, c, root.scope, key)
				if msg.err != nil {
					msg.failedFile = i + 1
					return
				}
			}
		}
		var target chatMediaTarget
		target, msg.err = readChatMediaTarget(ctx, c, params, root, draw)
		if msg.err != nil {
			return
		}
		msg.apply = func(m *coreModel, p *chatMediaPanel) tea.Cmd {
			if m.agentStartBlocked() || stage != "review" && target != want ||
				s.model != nil && s.model.reference(m.currentDriver()) != (coreModelRef{Driver: target.driver, Model: target.model}) ||
				checkCatalog && s.model == nil && root.scope.tree == "" && data.catalog.Main != target.model {
				p.failure(m.ui().text("目标、修订或在途请求已变，请重新核对", "Target, revision or pending request changed. Review again."))
				return nil
			}
			if checkCatalog {
				if note := m.checkTurnModels(s, data.catalog); note != "" {
					p.failure(note)
					return nil
				}
			}
			if note := target.problem(p.draft, p.scope.tree, m.ui()); note != "" {
				p.failure(note)
				return nil
			}
			for _, f := range p.draft.files {
				if key != "" && f.mediaID != "" {
					f.workspaceKey = key
				}
			}
			switch stage {
			case "review":
				p.page, p.send.target = "send", target
				return nil
			case "confirm":
				if len(files) > 0 {
					return p.nextUpload(m)
				}
			}
			return p.startApproved(m)
		}
		return
	})
}

func (p *chatMediaPanel) nextUpload(m *coreModel) tea.Cmd {
	t := p.send
	for t.index < len(p.draft.files) && p.draft.files[t.index].mediaID != "" {
		t.index++
		t.data = nil
	}
	if t.index == len(p.draft.files) {
		return p.checkTurn(m, "submit")
	}
	f := p.draft.files[t.index]
	if t.data == nil {
		original := *f
		index := t.index + 1
		return p.run(m, m.ui().text("复核所选原件", "Rechecking original file"), nil, func(context.Context) chatMediaMsg {
			data, err := original.read()
			return chatMediaMsg{err: err, failedFile: index, apply: func(m *coreModel, p *chatMediaPanel) tea.Cmd {
				p.send.data = data
				return p.nextUpload(m)
			}}
		})
	}
	params, label := f.nextUpload(p.scope, t.data, m.ui())
	label = fmt.Sprintf(m.ui().text("附件 %d/%d · %s", "Attachment %d/%d · %s"), t.index+1, len(p.draft.files), label)
	return p.writeMedia(m, params, f.meta, label, &chatMediaStep{file: f})
}

func (p *chatMediaPanel) startApproved(m *coreModel) tea.Cmd {
	t, d := p.send, p.draft
	params := t.params
	if d.needsMedia() && p.media == nil || !p.current(m) || m.agentStartBlocked() {
		p.failure(m.ui().text("授权或会话已变化", "Permissions or session changed."))
		return nil
	}
	var items []localipc.MediaAttachment
	for _, f := range d.files {
		if f.workspaceKey == "" || f.mediaID == "" {
			p.failure(m.ui().text("暂存信息不完整，请重选", "Incomplete staging information. Reselect."))
			return nil
		}
		items = append(items, localipc.MediaAttachment{MediaID: f.mediaID})
	}
	if err := params.SetAttachments(items); err != nil {
		p.failure(m.ui().text("附件标识冲突，请重选", "Conflicting attachment IDs. Reselect."))
		return nil
	}
	// Pin implicit defaults too. A concurrent change must not silently
	// redirect this request to a replacement main model.
	if params.Model == nil {
		params.Model = new(t.target.model)
	}
	if params.Driver == nil {
		params.Driver = new(t.target.driver)
	}
	c := p.main
	if p.media != nil {
		c, p.media = p.media, nil
	}
	m.closeChatMedia()
	return m.submitAgentTurn(c, params, t.selection, d)
}

// One original receipt per fragment. Do not keep the upload buffer, local
// source path or connection in the read-only receipt.
type chatMediaStep struct {
	receipt coreclient.ChatMediaReceipt
	file    *chatMediaFile
	export  localipc.MediaUploadResult
	path    string
	active  bool
}

func (p *chatMediaPanel) writeMedia(m *coreModel, params any, meta localipc.MediaUploadResult, label string, step *chatMediaStep) tea.Cmd {
	if p.media == nil || !p.current(m) || m.agentStartBlocked() {
		p.failure(m.ui().text("操作已失效，请重新核实原请求", "Operation expired. Verify the original request."))
		return nil
	}
	attempt, err := p.media.PrepareChatMedia(params, meta)
	if err != nil {
		p.failure(m.ui().chatMediaError(err))
		return nil
	}
	step.receipt, step.active = attempt.Receipt(), true
	w := &agentWrite{agentScope: p.scope, label: label, run: p.turn.RunID, head: p.head,
		receipt: step.receipt.AgentControlReceipt, step: step}
	if step.file == nil {
		w.run = p.outputs[p.focus].run
	}
	m.agentControl.pending = append(m.agentControl.pending, w)
	return p.run(m, label, w, func(ctx context.Context) chatMediaMsg {
		v, err := attempt.WriteOnce(ctx)
		return chatMediaMsg{result: v, err: err}
	})
}

func (m *coreModel) finishChatMediaStep(p *chatMediaPanel, w *agentWrite, msg chatMediaMsg) tea.Cmd {
	if !slices.Contains(m.agentControl.pending, w) || w.agentScope != p.scope || w.receipt.Key().OriginInstance != p.main.Negotiated().InstanceID ||
		msg.err != nil && (coreErrorCode(msg.err) == "" || coreErrorCode(msg.err) == localipc.CodeRunUnresolved) {
		p.failure(m.ui().agentVerifyNotice())
		p.page = "expired"
		return nil
	}
	m.removeAgentWrite(w)
	if msg.err != nil {
		if w.method() == localipc.MediaExport {
			switch coreErrorCode(msg.err) {
			case localipc.CodeExportConflict, localipc.CodeInvalidPath, localipc.CodePermissionDenied:
				p.page, p.note, p.path, p.scroll = "save", m.ui().chatMediaError(msg.err), "", 0
				return nil
			}
		}
		p.failure(w.label + " · " + w.step.rejection(msg.err, m.ui()))
		return nil
	}
	if f := w.step.file; f != nil {
		f.accept(msg.result)
		return p.nextUpload(m)
	}
	p.release()
	p.page, p.note = "draft", m.ui().text("已新建 WebP · ", "Created WebP · ")+w.step.path
	return nil
}
