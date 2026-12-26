package tui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type chainLaunch struct {
	media    bool
	profiles bool
	target   chainTarget
	name     string
	attempt  *coreclient.WorkflowStartAttempt
	write    *chainWrite
	started  localipc.StartTurnResult
}

type chainWrite struct {
	media   *coreclient.WorkflowMediaWrite
	step    string
	busy    bool
	batch   *chainBatch
	launch  *chainLaunch
	edit    *coreclient.WorkflowEdit
	profile coreclient.ProfileReceipt
}

func (w *chainWrite) key() localipc.GetCommandReceiptParams {
	switch {
	case w.media != nil:
		return w.media.Key()
	case w.launch != nil:
		return w.launch.attempt.Key()
	case w.edit != nil:
		return w.edit.Key()
	default:
		return w.profile.Query()
	}
}

func (p *starChain) existing(target chainTarget) bool {
	for i, l := range p.launches {
		if l.target.ref == target.ref && sameStarsPath(target.workspace, l.target.workspace) {
			p.show("receipt")
			p.focus = i
			return true
		}
	}
	if g := p.graph; g != nil && g.locked() && g.edit.Key().Method == localipc.WorkflowDelete && g.sameTemplate(target) {
		p.note = "模板删除结果待核实 · 按 1 再按 2 返回原请求"
		return true
	}
	return false
}

func (p *starChain) lookup(m *coreModel, w *chainWrite) tea.Cmd {
	if w.busy {
		p.note = "正在等待原请求，不能重复提交"
		return nil
	}
	if w.key().RequestID == "" {
		p.note = "未取得原请求编号，请逐笔人工核实"
		return nil
	}
	if m.client.Disconnected() {
		return m.reconnectStars()
	}
	dial := m.cfg.Redial
	return p.run(m, "只查原回执", w, true, func(ctx context.Context, c *coreclient.Client) chainMsg {
		var v chainMsg
		switch {
		case w.launch != nil && w.launch.media:
			return w.checkMedia(ctx, c, dial)
		case w.launch != nil:
			v.started, v.err = c.CheckWorkflowStart(ctx, w.launch.attempt)
		case w.edit != nil:
			_, v.err = c.CheckWorkflowWrite(ctx, w.edit)
		default:
			v.receipt, v.err = c.CheckProfileReceipt(ctx, w.profile)
		}
		return v
	})
}

func (p *starChain) written(m *coreModel, v chainMsg) tea.Cmd {
	w := v.job.write
	if coreErrorCode(v.err) == localipc.CodeRunUnresolved {
		p.note = "结果未知 · 已锁定原请求，R 只查回执"
		if w.batch != nil {
			w.batch.run = false
		}
		return nil
	}
	if l := w.launch; l != nil {
		if w.media != nil {
			p.forget(l)
			p.show("list")
			p.note = "已核实本步上传成功，未继续上传或启动，请重新选择并预检"
			if v.err != nil {
				p.note = "上传未获准 · " + chainError(v.err) + "，未启动"
			}
			return nil
		}
		if v.err != nil {
			p.forget(l)
			p.show("list")
			p.note = "启动未获准 · " + chainError(v.err) + "，请重新选择并预检"
			return nil
		}
		// Once settled, keep the two IDs for following, not the original
		// connection or a second copy of the task and attachment reference.
		l.started, l.attempt, l.write = v.started, nil, nil
		delete(p.drafts, l.target)
		if v.job.lookup {
			p.note = "已核实启动成功 · O 打开原树"
			return nil
		}
		return l.follow(m)
	}
	b := w.batch
	b.pending = nil
	if v.err != nil {
		b.run, b.rejected = false, chainError(v.err)
		p.note = "已停止 · " + b.rejected
		return nil
	}
	if w.edit != nil {
		b.graphSaved = true
	} else {
		b.roles[b.index].saved = true
	}
	if v.job.lookup {
		b.run = false
	}
	return p.verifyStep(m, !v.job.lookup)
}

func (p *starChain) forget(l *chainLaunch) {
	p.launches = slices.DeleteFunc(p.launches, func(v *chainLaunch) bool { return v == l })
}

func (l *chainLaunch) follow(m *coreModel) tea.Cmd {
	ref := l.target.ref
	return m.openStarsTask(localipc.WorkflowSessionSummary{Workspace: l.target.workspace, WorkflowRef: &ref, WorkflowName: l.name, TreeID: l.started.TreeID})
}

func (p *starChain) receiptKey(m *coreModel, key string) tea.Cmd {
	l := p.launches[p.focus]
	switch key {
	case "tab", "shift+tab":
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		p.focus = (p.focus + step + len(p.launches)) % len(p.launches)
		p.scroll, p.armed = 0, false
	case "o":
		if l.started.TreeID != "" {
			return l.follow(m)
		}
	case "n":
		if l.started.TreeID != "" {
			dir, err := (chainDirectory{path: l.target.workspace, label: "来源项目"}).resolve()
			if err != nil {
				p.note = "来源目录已失效"
				return nil
			}
			p.dir = dir
			p.forget(l)
			p.show("list")
			p.rows, p.shown = nil, nil
			return p.inspect(m, l.target.ref, "", "prepare")
		}
	case "r":
		if l.started.TreeID == "" {
			return p.lookup(m, l.write)
		}
	case "v":
		if l.started.TreeID == "" && !l.write.busy {
			p.armed = true
			p.scroll = 0
		}
	case "left":
		p.armed = false
	case "enter":
		if l.started.TreeID == "" && p.armed && !l.write.busy {
			p.forget(l)
			p.show("list")
			p.note = "已逐笔人工核实并解除启动锁，未重发 · R 刷新"
		}
	}
	return nil
}

func (p *starChain) batchKey(m *coreModel, key string) tea.Cmd {
	b := p.batch
	if w := b.pending; w != nil {
		switch key {
		case "r":
			return p.lookup(m, w)
		case "v":
			if !w.busy {
				p.armed = true
				p.scroll = 0
			}
		case "left":
			p.armed = false
		case "enter":
			if p.armed && !w.busy {
				// Do not infer success or retry. The old batch is retired.
				// A fresh proposal must scan all occupied IDs again.
				p.batch = nil
				p.show("list")
				p.note = "已逐笔人工核实，未继续写入 · R 重读目录"
			}
		}
		return nil
	}
	switch key {
	case "r":
		if b.graphSaved {
			return p.verifyStep(m, false)
		}
	case "o":
		if b.complete && sameStarsPath(b.dir.path, p.dir.path) {
			return p.inspect(m, chainRef(b.graph), "", "prepare")
		}
	case "x":
		p.batch = nil
		return p.load(m)
	case "right":
		p.armed = true
	case "left":
		p.armed = false
	case "enter":
		if !p.armed || b.complete {
			return nil
		}
		return p.beginBatch(m, false)
	}
	return nil
}
