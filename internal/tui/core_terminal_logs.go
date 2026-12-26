package tui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type terminalLogs struct {
	filter  localipc.LogsFilter
	head    diagnostics.Sequence
	before  []diagnostics.Sequence
	older   *diagnostics.Sequence
	dropped uint64
	rows    []inspectItem
	cursor  coreclient.LogCursor
	follow  *terminalFollow
	trimmed bool
}

type terminalFollow struct {
	ctx  context.Context
	stop context.CancelFunc
}

type terminalLogMsg struct {
	follow *terminalFollow
	conn   *coreclient.Logs
	item   coreclient.LogItem
	err    error
}

func (l *terminalLogs) stopFollow() {
	if l.follow != nil {
		l.follow.stop()
		l.follow = nil
	}
}

func (lang uiLanguage) terminalLogRow(e diagnostics.Entry, g *localipc.LogGapRange) inspectItem {
	tr := lang.text
	if g != nil {
		label := fmt.Sprintf(tr("缺口 #%d–#%d · %s", "Gap #%d–#%d · %s"), g.FromSeq, g.ToSeq, g.Code)
		return inspectItem{label: label, body: label}
	}
	label := fmt.Sprintf("#%d %s %s/%s · %s", e.Seq, e.Level, e.Component, e.Operation, e.Result)
	lines := []string{label, e.At}
	for _, v := range [][2]string{{tr("树", "Tree"), e.TreeID}, {tr("轮次", "Turn"), e.RunID}, {tr("任务", "Task"), e.TaskID}, {tr("关联号", "Correlation ID"), e.CorrelationID},
		{tr("实例", "Instance"), e.InstanceID}, {tr("提供方（匿名）", "Provider (anonymous)"), e.ProviderID.String()}, {tr("驱动", "Driver"), e.Attrs.Driver}, {tr("回收范围", "Reclaim scope"), e.Attrs.ReclaimScope}} {
		if v[1] != "" {
			lines = append(lines, v[0]+" "+starText(v[1]))
		}
	}
	if e.DurationMS != nil {
		lines = append(lines, fmt.Sprintf(tr("耗时 %d ms", "Duration %d ms"), *e.DurationMS))
	}
	if e.Attrs.HTTPStatus != nil {
		lines = append(lines, fmt.Sprintf("HTTP %d", *e.Attrs.HTTPStatus))
	}
	if e.Attrs.Count != nil {
		lines = append(lines, fmt.Sprintf(tr("数量 %d", "Count %d"), *e.Attrs.Count))
	}
	if f := e.Failure; f != nil {
		lines = append(lines, tr("失败 ", "Failure ")+strings.Join([]string{f.Source, f.Stage, f.Code, f.Check, f.RuntimeReason}, " "))
	}
	return inspectItem{label: label, body: strings.Join(lines, "\n")}
}

func (lang uiLanguage) terminalLogProblem(err error) string {
	tr := lang.text
	switch coreErrorCode(err) {
	case "cursor_ahead":
		return tr("游标超出范围，按 R 从最新页重读", "Cursor out of range. R reloads the latest page.")
	case "unsupported_command", "instance_changed", "diagnostics_connection_required":
		return tr("诊断连接未获授权或实例已变化", "Diagnostics access denied or instance changed.")
	case "diagnostics_unavailable":
		return tr("Core 诊断不可用", "Core diagnostics unavailable.")
	}
	return tr("日志专线中断，按 R 重读最新页", "Log connection lost. R reloads the latest page.")
}

// A fresh read replaces the entire filter and cursor together. History
// always uses the original head, including a return to its first page.
func (p *terminalPanel) loadLogs(m *coreModel, filter localipc.LogsFilter, before []diagnostics.Sequence) tea.Cmd {
	p.stopRead()
	oldHead, dial, lang := p.logs.head, m.cfg.Redial, p.lang
	p.logs = terminalLogs{filter: filter}
	p.focus, p.scroll, p.detail = 0, 0, false
	req := localipc.LogsQueryParams{LogsFilter: filter, Limit: localipc.LogsDefaultLimit}
	if before != nil {
		req.HeadSeq = &oldHead
		if len(before) > 0 {
			req.BeforeSeq = &before[len(before)-1]
		}
	}
	return p.start(m, lang.text("读取脱敏诊断日志", "Loading redacted diagnostic logs"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		conn, err := c.OpenLogs(ctx, dial)
		if err != nil {
			return terminalMsg{problem: lang.terminalLogProblem(err)}
		}
		defer conn.Close()
		page, err := conn.Query(ctx, req)
		if err != nil {
			return terminalMsg{problem: lang.terminalLogProblem(err)}
		}
		l := terminalLogs{filter: filter, head: page.HeadSeq, before: before, older: page.NextBeforeSeq, dropped: page.IngressDropped,
			cursor: coreclient.LogCursor{InstanceID: c.Negotiated().InstanceID, Seq: page.HeadSeq, Ephemeral: c.Negotiated().Mode == localipc.ModeEphemeral}}
		if page.Gap != nil {
			l.rows = append(l.rows, lang.terminalLogRow(diagnostics.Entry{}, page.Gap))
		}
		for _, e := range page.Entries {
			l.rows = append(l.rows, lang.terminalLogRow(e, nil))
		}
		return terminalMsg{apply: func(p *terminalPanel, _ *coreModel) tea.Cmd {
			p.logs, p.focus = l, max(0, len(l.rows)-1)
			return nil
		}}
	})
}

func (p *terminalPanel) followLogs(m *coreModel) tea.Cmd {
	tr := p.lang.text
	l := &p.logs
	if l.follow != nil {
		l.stopFollow()
		p.note = tr("已停止跟随，按 F 从已读位置继续", "Following stopped. F resumes from the last entry.")
		return nil
	}
	if len(l.before) != 0 || l.cursor.InstanceID == "" {
		p.note = tr("按 R 读取最新页后再跟随", "Press R for the latest page before following.")
		return nil
	}
	ctx, stop := context.WithCancel(m.ctx)
	f := &terminalFollow{ctx, stop}
	l.follow, p.note = f, tr("正在连接日志专线", "Connecting to log stream")
	c, dial, filter, cursor := m.client, m.cfg.Redial, l.filter, l.cursor
	p.focus = max(0, len(l.rows)-1)
	return func() tea.Msg {
		setup, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		conn, err := c.OpenLogs(setup, dial)
		if err == nil {
			// Closing the dedicated connection interrupts an outstanding
			// Next even if Bubble Tea exits before dispatching this reply.
			context.AfterFunc(ctx, func() { _ = conn.Close() })
			_, err = conn.Subscribe(setup, filter, cursor)
			if err != nil {
				stop()
			}
		}
		return terminalLogMsg{follow: f, conn: conn, err: err}
	}
}

func (m *coreModel) receiveTerminalLog(msg terminalLogMsg) tea.Cmd {
	tr := m.ui().text
	m.syncTerminal()
	p := m.terminal.panel
	if p == nil || msg.follow == nil || p.logs.follow != msg.follow {
		return nil
	}
	l := &p.logs
	if msg.err != nil {
		l.stopFollow()
		p.note = p.lang.terminalLogProblem(msg.err)
		if coreTransportLost(msg.err) && l.cursor.InstanceID != "" {
			p.note = tr("专线断开，按 F 从已读位置补读或 R 重新读取", "Log connection lost. F catches up, R reloads.")
		} else {
			p.logs, p.focus, p.detail = terminalLogs{filter: l.filter}, 0, false
		}
		return nil
	}
	if msg.item.Cursor.InstanceID == "" {
		p.note = tr("跟随中 · F 停止", "Following · F stop")
	} else {
		tail := p.focus == max(0, len(l.rows)-1) && !p.detail
		l.rows = append(l.rows, p.lang.terminalLogRow(msg.item.Entry, msg.item.Gap))
		l.cursor = msg.item.Cursor
		if len(l.rows) > localipc.LogsMaxLimit {
			l.rows = slices.Delete(l.rows, 0, 1)
			l.trimmed = true
			if p.focus == 0 && p.detail {
				p.detail, p.scroll = false, 0
			}
			p.focus = max(0, p.focus-1)
		}
		if tail {
			p.focus = len(l.rows) - 1
		}
	}
	return func() tea.Msg {
		item, err := msg.conn.Next(msg.follow.ctx)
		return terminalLogMsg{follow: msg.follow, conn: msg.conn, item: item, err: err}
	}
}

func (p *terminalPanel) editLogTree(m *coreModel) tea.Cmd {
	id := p.editor.text
	if id != "" && !coreID.MatchString(id) {
		p.note = p.lang.text("树 ID 须为 32 位小写十六进制", "Enter a 32-digit lowercase hexadecimal tree ID.")
		return nil
	}
	p.edit, p.editor = "", coreAnswerEditor{}
	f := p.logs.filter
	f.TreeID = id
	return p.loadLogs(m, f, nil)
}

func (p *terminalPanel) logsKey(m *coreModel, key string) tea.Cmd {
	l := &p.logs
	f := l.filter
	switch key {
	case "enter":
		if p.focus < len(l.rows) {
			p.detail, p.scroll = true, 0
		}
		return nil
	case "f":
		return p.followLogs(m)
	case "l":
		levels := []diagnostics.Level{"", diagnostics.Debug, diagnostics.Info, diagnostics.Warn, diagnostics.Error}
		f.Level = levels[(slices.Index(levels, f.Level)+1)%len(levels)]
	case "c":
		components := []string{"", "core", "inspection", "worktree", "config", "proctree", "modelcatalog", "injectscan"}
		f.Component = components[(slices.Index(components, f.Component)+1)%len(components)]
	case "t":
		if f.TreeID == m.root.TreeID {
			f.TreeID = ""
		} else {
			f.TreeID = m.root.TreeID
		}
	case "/":
		l.stopFollow()
		p.edit, p.note = p.lang.text("树 ID · 留空查全部", "Tree ID · Leave blank for all"), ""
		p.editor = coreAnswerEditor{text: f.TreeID, cursor: len(f.TreeID)}
		return nil
	case "x":
		f = localipc.LogsFilter{}
	case "[":
		if l.older != nil {
			return p.loadLogs(m, f, append(l.before, *l.older))
		}
		return nil
	case "]":
		if n := len(l.before); n > 0 {
			return p.loadLogs(m, f, l.before[:n-1])
		}
		return nil
	default:
		return nil
	}
	return p.loadLogs(m, f, nil)
}

func (p *terminalPanel) logScreen() terminalScreen {
	tr := p.lang.text
	l := &p.logs
	title := fmt.Sprintf(tr("诊断 · 截至 #%d · 入口丢弃 %d", "Diagnostics · Through #%d · Dropped at ingress %d"), l.cursor.Seq, l.dropped)
	if l.follow != nil {
		title = tr("跟随中 · ", "Following · ") + title
	}
	if l.trimmed {
		title = tr("仅最近 256 条 · ", "Latest 256 only · ") + title
	}
	if l.older != nil {
		title += tr(" · [ 更早", " · [ older")
	}
	f := l.filter
	scope := cmp.Or(string(f.Level), tr("全部级别", "All levels")) + " · " + cmp.Or(f.Component, tr("全部组件", "All components")) + " · " + cmp.Or(f.TreeID, tr("所有项目", "All projects"))
	return terminalScreen{title: title, scope: scope, rows: l.rows, empty: tr("本页无匹配记录", "No matches on this page"),
		hints: tr("F 跟随/停止  L 级别  C 组件  T 当前树  / 树 ID  X 重置  [ ] 早/晚  Enter 详情  R 最新", "F follow/stop  L level  C component  T this tree  / tree ID  X reset  [ ] older/newer  Enter details  R latest")}
}
