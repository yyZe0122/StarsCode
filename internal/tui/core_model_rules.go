package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (l uiLanguage) modelRuleProblem(err error) string {
	switch coreErrorCode(err) {
	case localipc.CodeConfigConflict, localipc.CodeProfileConflict:
		return l.text("版本冲突 · 未覆盖，请重新读取后对照草稿", "Revision conflict. Nothing overwritten. Reload and compare the draft.")
	case localipc.CodeInvalidInput, localipc.CodeRulesError:
		return l.text("规则无效，请核对正文、具名块和扫描结果", "Invalid rules. Check text, named blocks and scan results.")
	case localipc.CodeUnknownModel, localipc.CodeBindingMismatch:
		return l.text("目标模型或模板已变化，请重新核对", "Model or template changed. Check again.")
	case localipc.CodeCancelled:
		return l.text("已取消，未提交", "Cancelled. Nothing submitted.")
	}
	return l.connectError(err)
}

func (m *coreModel) openModelRule(scope driver.Scope) tea.Cmd {
	return m.readModelRule(scope, false)
}

func (m *coreModel) readModelRule(scope driver.Scope, compare bool) tea.Cmd {
	l := m.ui()
	o := m.modelPicker.options
	caps := m.client.Negotiated()
	if !m.cfg.Persistent || !caps.Allows(localipc.ModelRuleGet) || !caps.Allows(localipc.ModelRulePreview) {
		o.note = l.text("读取模型提示词需要持久 Core 和 profiles 权限", "Reading prompts requires persistent Core and profiles permission.")
		return nil
	}
	if m.connect.pending != nil {
		return m.openConnect("", true)
	}
	ref := o.focused
	if !ref.valid() {
		o.note = l.text("请先聚焦已配置的完整模型引用", "Focus a configured model with a full reference.")
		return nil
	}
	target := localipc.ModelRuleTarget{Model: ref.Model, Scope: scope, Workspace: m.cfg.Workspace}
	var edited string
	if compare {
		edited = o.editor.text
		if problem := o.editProblem(edited); problem != "" {
			o.note = problem
			return nil
		}
	}
	return m.readModelOptions(l.text("读取", "Reading ")+l.text(starScope(scope), string(scope))+l.text("模型提示词", " model prompt"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		got, err := c.ModelRuleGet(ctx, target)
		if err != nil {
			return coreModelData{problem: l.modelRuleProblem(err)}
		}
		v := got.Rule
		if v.Driver != ref.Driver || v.Model != target.Model || v.Scope != scope || !driver.ValidProfileRevision(v.Revision) {
			return coreModelData{problem: l.modelCatalogProblem()}
		}
		return coreModelData{rule: v}
	}, func(d coreModelData) tea.Cmd {
		r := d.rule
		if o.editProblem(r.Text) != "" {
			o.note = l.text("当前层含控制字符或疑似凭据，未显示或编辑", "Control characters or possible secrets. Display and editing blocked.")
			return nil
		}
		edit := func(text string) tea.Cmd {
			o.editText("rule", l.text(starScope(scope), string(scope))+l.text("提示词 · ", " prompt · ")+ref.Model, text, func(text string) tea.Cmd {
				draft := localipc.ModelRuleDraft{Target: target, ExpectedRevision: r.Revision, Text: text, PromptLanguage: m.promptLanguage()}
				return m.previewModelRule(draft, r)
			})
			o.reload = func() tea.Cmd { return m.readModelRule(scope, true) }
			if !r.Mapped {
				o.note = l.text("此层未设置 · 保存时新建独立规则", "Layer unset · Save creates a separate rule")
			} else if r.Shared {
				o.note = l.text("共用映射 · 保存时分离为独立规则", "Shared mapping · Saving creates a separate rule")
			}
			return nil
		}
		if !compare {
			return edit(r.Text)
		}
		lines := []string{l.text("对照最新", "Compare latest ") + l.text(starScope(scope), string(scope)) + l.text("层 · ", " layer · ") + ref.Model, target.Workspace, l.text("最新修订 ", "Latest revision ") + r.Revision,
			l.text("确认仅更新编辑基准并保留草稿，仍须重新预览、确认才会写入。", "Confirm to update the editing base and retain the draft. Preview and confirm again before saving."), l.text("── 最新正文 ──", "── Latest text ──")}
		lines = append(lines, strings.Split(r.Text, "\n")...)
		lines = append(lines, l.text("── 当前草稿 ──", "── Current draft ──"))
		lines = append(lines, strings.Split(edited, "\n")...)
		o.ask(lines, func() tea.Cmd { return edit(edited) })
		return nil
	})
}

func (m *coreModel) previewModelRule(draft localipc.ModelRuleDraft, original localipc.ModelRuleView) tea.Cmd {
	l := m.ui()
	o := m.modelPicker.options
	return m.readModelOptions(l.text("预览全局与项目合成结果", "Previewing global and project rules"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		v, err := c.ModelRulePreview(ctx, draft)
		if err != nil {
			return coreModelData{problem: l.modelRuleProblem(err)}
		}
		p := v.Preview
		if p.ExpectedRevision != draft.ExpectedRevision || !driver.ValidProfileRevision(p.PreviewRevision) {
			return coreModelData{problem: l.modelCatalogProblem()}
		}
		return coreModelData{preview: p}
	}, func(d coreModelData) tea.Cmd {
		p, t := d.preview, draft.Target
		change := l.text("更新此层", "Update layer")
		if !original.Mapped {
			change = l.text("新增此层", "Add layer")
		}
		if draft.Text == "" {
			change = l.text("清空此层正文", "Clear layer text")
		}
		lines := []string{change + " · " + l.text(starScope(t.Scope), string(t.Scope)) + " · " + t.Model, l.text("预览项目 · ", "Preview project · ") + starText(t.Workspace)}
		if t.Scope == driver.GlobalScope {
			lines = append(lines, l.text("保存影响所有项目，预览叠加当前项目。", "Saving affects every project. Preview includes the current project."))
		} else {
			lines = append(lines, l.text("只写当前项目，规则文件可能随项目共享。", "Write only to this project. Rule files may be shared with it."))
		}
		lines = append(lines, l.text("后续调用会将合成规则发给模型。不会提交对话。", "Future calls send merged rules to the model. No conversation is submitted now."))
		if original.Shared {
			lines = append(lines, l.text("将单独保存本模型，其他共享目标不变。", "Save separately for this model. Other shared targets stay unchanged."))
		}
		lines = append(lines, fmt.Sprintf(l.text("合成摘要 · %s · %d 字节", "Merged summary · %s · %d bytes"), p.Role, p.Bytes), "SHA-256 "+p.SHA256)
		for _, src := range p.Sources {
			lines = append(lines, fmt.Sprintf(l.text("%s · %s · 保留 %d / %d 字", "%s · %s · Kept %d / %d characters"), src.Level, starText(src.File), src.KeptRunes, src.MergedRunes))
		}
		for _, r := range p.Overrides {
			op := l.text("覆盖", "Override")
			if r.Cleared {
				op = l.text("清空", "Clear")
			}
			lines = append(lines, fmt.Sprintf("%s %s · %s → %s", op, starText(r.Name), r.From, r.To))
		}
		if p.Warning {
			lines = append(lines, l.text("扫描警告 · 请先核对正文", "Scan warning · Review text first"))
		}
		if p.Truncated {
			lines = append(lines, l.text("合成结果已截断", "Merged result truncated"))
		}
		lines = append(lines, l.text("原修订 ", "Original revision ")+p.ExpectedRevision, l.text("预览修订 ", "Preview revision ")+p.PreviewRevision)
		if p.Blocked || !m.client.Negotiated().Allows(localipc.ModelRuleSave) || draft.Text == original.Text {
			o.ask(lines, nil)
			o.note = l.text("仅预览 · 未修改或不可保存", "Preview only · Unchanged or unavailable for saving")
			return nil
		}
		params := localipc.ModelRuleSaveParams{Draft: draft, PreviewRevision: p.PreviewRevision}
		o.ask(lines, func() tea.Cmd { return m.saveModelRule(params) })
		return nil
	})
}

type coreModelRuleMsg struct {
	write   *connectWrite
	job     *connectJob
	outcome connectOutcome
}

func modelRuleOutcome(query localipc.GetCommandReceiptParams, err error) connectOutcome {
	return uiLanguage(false).modelRuleOutcome(query, err)
}

func (l uiLanguage) modelRuleOutcome(query localipc.GetCommandReceiptParams, err error) connectOutcome {
	out := connectOutcome{method: query.Method, requestID: query.RequestID}
	if err != nil {
		out.unknown = coreErrorCode(err) == localipc.CodeRunUnresolved
		out.problem = l.modelRuleProblem(err)
		if out.unknown {
			out.problem = l.text("提示词写入待核实，请只查原请求", "Prompt write unverified. Check the original request only.")
		}
	}
	return out
}

func (m *coreModel) saveModelRule(params localipc.ModelRuleSaveParams) tea.Cmd {
	l := m.ui()
	o := m.modelPicker.options
	target := params.Draft.Target
	if m.connect.pending != nil {
		return m.openConnect("", true)
	}
	if !m.cfg.Persistent || !m.client.Negotiated().Allows(localipc.ModelRuleSave) || o.scope != m.modelScope() ||
		o.editor == nil || o.editor.text != params.Draft.Text || target.Model != o.focused.Model || target.Workspace != m.cfg.Workspace {
		o.note = l.text("目标或草稿已变化，未写入", "Target or draft changed. Nothing written.")
		return nil
	}
	if target.Scope == driver.ProjectScope {
		if reason := m.terminalWorkspaceBlock(target.Workspace); reason != "" {
			o.note = reason
			return nil
		}
	}
	attempt, err := m.client.PrepareModelRuleSave(params)
	if err != nil {
		o.note = l.modelRuleProblem(err)
		return nil
	}
	ctx, stop := context.WithTimeout(m.ctx, connectTimeout)
	query := attempt.Query()
	w := &connectWrite{query: query, job: &connectJob{kind: l.text("保存模型提示词", "Saving model prompt"), stop: stop},
		target: connectTarget{manage: l.text(starScope(target.Scope), string(target.Scope)) + l.text("模型提示词", " model prompt"), id: target.Model, ref: target.Model + " · " + modelSafeText(target.Workspace), rulePreview: params.PreviewRevision}}
	if target.Scope == driver.ProjectScope {
		w.target.ruleWorkspace = target.Workspace
	}
	// Use the same global latch and F2 receipt screen as config_apply.
	m.connect.pending, o.saving = w, w
	job := w.job
	o.review, o.confirm = nil, nil
	return func() tea.Msg {
		defer stop()
		return coreModelRuleMsg{w, job, l.modelRuleOutcome(query, attempt.WriteOnce(ctx))}
	}
}

func (m *coreModel) receiveModelRuleSave(msg coreModelRuleMsg) {
	w, out := msg.write, msg.outcome
	if w != m.connect.pending || w.job == nil || w.job != msg.job || w.query.Method != out.method || w.query.RequestID != out.requestID {
		return
	}
	w.job = nil
	defer m.refresh(false)
	p := m.modelPicker
	if p == nil || p.options == nil || p.options.saving != w || p.options.scope != m.modelScope() || m.client.Disconnected() {
		if !out.unknown {
			w.late = &out
		}
		return
	}
	o := p.options
	o.saving = nil
	if out.unknown {
		o.show("menu", m.ui().text("提示词写入待核实 · 勿重发", "Prompt write unverified · Do not resubmit"))
		o.add(m.ui().text("核实原请求", "Verify original request"), func() tea.Cmd { return m.openConnect("", true) })
		return
	}
	m.connect.pending = nil
	if out.problem != "" {
		o.note = out.problem
		return
	}
	m.modelOptionsMenu()
	o.note = m.ui().text("已保存", "Saved ") + w.target.manage + " · " + w.target.id
}
