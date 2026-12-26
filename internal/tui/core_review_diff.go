package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (l uiLanguage) reviewRepositories(ctx context.Context, c *coreclient.Client, workspace string) (inspectPage, error) {
	r, err := c.WorkspaceGitSummary(ctx, localipc.WorkspaceGitSummaryParams{Workspace: workspace})
	if err != nil {
		return inspectPage{}, err
	}
	p := inspectPage{title: l.text("选择 Git 仓库", "Choose Git repository"), note: l.text("主仓与一级独立子仓 · 仅查看所选仓库", "Main repository and direct subrepositories · Selected repository only")}
	page := r.WorkspaceGitSummary
	if page.Incomplete {
		p.note = l.text("统计或仓库清单不完整", "Incomplete statistics or repository list")
	}
	add := func(name string, s localipc.GitSummary) {
		label := fmt.Sprintf(l.text("%s · +%d −%d · 未跟踪 %d", "%s · +%d −%d · Untracked %d"), name, s.Additions, s.Deletions, s.UntrackedCount)
		if s.Incomplete {
			label += l.text(" · 不完整", " · Incomplete")
		}
		p.items = append(p.items, inspectItem{label: label, open: &inspectQuery{method: localipc.WorkspaceDiff, section: name}})
	}
	add(".", page.GitSummary)
	for _, repo := range page.Subrepos {
		add(repo.Path, repo.GitSummary)
	}
	return p, nil
}

func (q inspectQuery) reviewWorkspace(ctx context.Context, c *coreclient.Client, workspace string) (inspectPage, inspectPatch, error) {
	if q.section != "." {
		if !localipc.ValidGitSubrepo(q.section) {
			return inspectPage{}, inspectPatch{}, localipc.Error{Code: localipc.CodeInvalidWorkspace}
		}
		workspace = filepath.Join(workspace, q.section)
	}
	return q.readDiff(ctx, c, workspace, "")
}

type reviewLine struct {
	old, next int
	text      string
}

func (r reviewLine) location(l uiLanguage) string {
	switch {
	case r.old > 0 && r.next > 0:
		return fmt.Sprintf(l.text("旧 %d · 新 %d", "Old %d · New %d"), r.old, r.next)
	case r.old > 0:
		return fmt.Sprintf(l.text("旧 %d", "Old %d"), r.old)
	case r.next > 0:
		return fmt.Sprintf(l.text("新 %d", "New %d"), r.next)
	}
	return ""
}

var reviewHunk = regexp.MustCompile("^@@ -([0-9]+)(?:,([0-9]+))? \\+([0-9]+)(?:,([0-9]+))? @@")

// Only complete unified hunks produce quote targets. A missing count is
// one, an explicit zero is an empty side. A no-newline marker consumes
// neither side and carries no line numbers.
func reviewPatchRows(text string) []reviewLine {
	var rows []reviewLine
	var old, next, removed, added int
	for raw := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		r := reviewLine{text: strings.ReplaceAll(strings.TrimSuffix(raw, "\r"), "\t", "    ")}
		if h := reviewHunk.FindStringSubmatch(raw); h != nil {
			if removed != 0 || added != 0 {
				return nil
			}
			for i, n := range []*int{&old, &removed, &next, &added} {
				v := h[i+1]
				if v == "" {
					v = "1"
				}
				number, err := strconv.ParseInt(v, 10, 32)
				if err != nil {
					return nil
				}
				*n = int(number)
			}
			if old == 0 && removed != 0 || next == 0 && added != 0 {
				return nil
			}
		} else {
			if len(rows) == 0 || raw == "" {
				return nil
			}
			switch raw[0] {
			case ' ', '+', '-':
				if raw[0] != '+' {
					r.old, old, removed = old, old+1, removed-1
				}
				if raw[0] != '-' {
					r.next, next, added = next, next+1, added-1
				}
				if removed < 0 || added < 0 {
					return nil
				}
			case '\\':
			default:
				return nil
			}
		}
		rows = append(rows, r)
	}
	if removed != 0 || added != 0 {
		return nil
	}
	return rows
}

func (p *coreReview) showReviewPatch() {
	if starSensitive(p.patch.text) {
		p.page.note = p.lang.text("疑似凭据，已隐藏", "Possible secret hidden")
		return
	}
	p.rows = reviewPatchRows(p.patch.text)
	if len(p.rows) == 0 {
		p.page.note = p.lang.text("差异块不完整，只读，无法引用", "Incomplete diff hunk. Read only, quoting unavailable.")
		return
	}
	p.page.full = false
	p.page.note = p.lang.text("项目工作树 · 含任务前已有改动", "Project worktree · Includes pre-existing changes")
	p.page.details = []string{p.lang.text("仓库 ", "Repository ") + p.section + " · " + p.lang.gitGroup(p.patch.group) + " · " + p.patch.entry.Path}
	p.page.items = make([]inspectItem, len(p.rows))
	for i, row := range p.rows {
		label := row.text
		if location := row.location(p.lang); location != "" {
			label = location + "  " + label
		}
		p.page.items[i] = inspectItem{label: label, body: label}
	}
}

type reviewQuote struct {
	draft, text string
	scroll      int
}

func (p *coreReview) reference() string {
	if p.method != localipc.WorkspaceDiff || len(p.rows) == 0 || p.entry == "" || p.patch.entry.EntryID != p.entry ||
		(p.patch.group != "已暂存" && p.patch.group != "未暂存") {
		return ""
	}
	row := p.rows[p.focus]
	location := row.location(p.lang)
	if location == "" || starUnsafe(p.section, false) || starUnsafe(p.patch.entry.Path, false) || starUnsafe(row.text, false) {
		return ""
	}
	text := p.lang.text("Git · 仓库 ", "Git · Repository ") + p.section + " · " + p.lang.gitGroup(p.patch.group) + " · " + p.patch.entry.Path + " · " + location + "\n> " + row.text
	if starSensitive(text) {
		return ""
	}
	return text
}

func (p *coreReview) canQuote(m *coreModel) bool {
	return p.current(m) && p.allowed(m) && m.readyToWrite() && !m.sessionReadOnly() &&
		(m.panelMode == coreNoPanel || m.panelMode == coreTasksPanel) &&
		m.modelPicker == nil && m.directory == nil && !m.connectActive() && m.selections[m.draftKey].profile == nil &&
		!m.agentControlActive() && !m.agentStartBlocked() && m.handoff == nil && m.shared == nil &&
		m.binding.handoffState != localipc.HandoffPending && m.binding.handoffState != localipc.HandoffUnconfirmed &&
		m.pendingHandoffs[m.draftKey] == nil && !m.stars.open && m.starProfiles.panel == nil &&
		(m.draftKey != "" || !m.starStartPending()) && (m.draftKey == "" || m.client.Negotiated().Allows(localipc.RootView))
}

func (m *coreModel) prepareReviewQuote(p *coreReview) {
	text := p.reference()
	if text == "" {
		p.note = m.ui().text("仅可引用已暂存或未暂存的可见文本行", "Quote only visible staged or unstaged text lines.")
	} else if !p.canQuote(m) {
		p.note = m.ui().text("普通草稿当前不可编辑，未引用", "Chat draft unavailable. Nothing quoted.")
	} else {
		p.quote = &reviewQuote{draft: m.input.Value(), text: text}
		p.note = ""
	}
}

func (m *coreModel) checkReviewQuote(p *coreReview) tea.Cmd {
	quote := p.quote
	if !p.canQuote(m) || quote.draft != m.input.Value() || quote.text != p.reference() {
		p.quote, p.note = nil, m.ui().text("目标或草稿已变化，未引用", "Target or draft changed. Nothing quoted.")
		return nil
	}
	ctx, stop := context.WithTimeout(m.ctx, 35*time.Second)
	p.stop = stop
	target, q, patch := p.target, p.inspectQuery, p.patch
	return func() tea.Msg {
		defer stop()
		msg := coreReviewMsg{target: p, quote: quote}
		// Porcelain metadata can be identical after editing an unstaged
		// file. Re-read and compare the entire patch, not just the entry ID.
		_, actual, err := q.reviewWorkspace(ctx, target.client, target.workspace)
		if err != nil {
			msg.err = err
		} else if actual != patch {
			msg.err = localipc.Error{Code: localipc.CodeDiffStale}
		} else if tree := target.turn.TreeID; tree != "" {
			r, err := target.client.RootView(ctx, localipc.RootViewParams{Workspace: target.workspace, TreeID: tree})
			v := r.RootView
			if err != nil {
				msg.err = err
			} else if v.TreeID != tree || v.TreeKind != localipc.TreeKindAgent || v.ArchivedAt != "" || v.HeadSeq < q.head ||
				v.RunID != target.latest || v.Selection != target.recipient || v.HandoffState != target.handoff {
				msg.err = localipc.Error{Code: localipc.CodeHeadConflict}
			}
		}
		return msg
	}
}

func (m *coreModel) finishReviewQuote(p *coreReview, quote *reviewQuote) {
	p.quote = nil
	if !p.canQuote(m) || quote.draft != m.input.Value() || quote.text != p.reference() {
		p.note = m.ui().text("目标或草稿已变化，未引用", "Target or draft changed. Nothing quoted.")
		return
	}
	text := quote.draft
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += quote.text
	// The textarea can silently drop lines at its paste limit. Publish the
	// replacement only if it preserved both the original and the quote.
	next := m.input
	next.SetValue(text)
	if next.Value() != text {
		p.note = m.ui().text("输入框无法完整追加引用，已保留原稿", "The full quote would not fit. Original draft kept.")
		return
	}
	next.CursorEnd()
	m.input = next
	p.note = m.ui().text("已追加到普通草稿，未发送", "Appended to chat draft. Nothing sent.")
	m.refresh(false)
}
