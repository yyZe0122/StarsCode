package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type chatMediaOutput struct {
	run        string
	start, end int64
	ref        providerapi.MediaRef
}

func (r chatMediaRoot) generated(ctx context.Context, c *coreclient.Client, before int64, run string) ([]chatMediaOutput, int64, error) {
	if err := r.check(ctx, c); err != nil {
		return nil, 0, err
	}
	q := localipc.RootTurnsParams{Workspace: r.scope.workspace, TreeID: r.scope.tree, HeadSeq: r.head, RunID: run, IncludeMedia: true}
	if run == "" {
		q.Limit = new(localipc.RootTurnsMaxLimit)
		if before > 0 {
			q.BeforeStartSeq = new(before)
		}
	}
	v, err := c.RootTurns(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	var outputs []chatMediaOutput
	for _, t := range slices.Backward(v.RootTurns.Turns) {
		if t.Media == nil {
			continue
		}
		ref := *t.Media
		if t.State != "completed" || t.Source != "user" || ref.Validate() != nil || ref.TreeID != r.scope.tree ||
			ref.MIME != "image/webp" || ref.Bytes > providerapi.MaxImageBytes {
			return nil, 0, localipc.Error{Code: localipc.CodeInvalidResult}
		}
		outputs = append(outputs, chatMediaOutput{t.RunID, t.StartSeq, t.EndSeq, ref})
	}
	return outputs, v.RootTurns.NextBeforeStartSeq, nil
}

func (p *chatMediaPanel) loadOutputs(m *coreModel, before int64) tea.Cmd {
	main, dial, c, root := p.main, m.cfg.Redial, p.media, p.root()
	return p.run(m, m.ui().text("只读生成图引用", "Reading generated image references"), nil, func(ctx context.Context) (msg chatMediaMsg) {
		if c == nil {
			c, msg.err = main.OpenChatMedia(ctx, dial)
			if msg.err != nil {
				return
			}
			msg.opened = c
		}
		outputs, next, err := root.generated(ctx, c, before, "")
		msg.err = err
		msg.apply = func(m *coreModel, p *chatMediaPanel) tea.Cmd {
			p.page, p.focus, p.scroll = "outputs", 0, 0
			p.outputs, p.before = outputs, next
			return nil
		}
		return
	})
}

func chatMediaExportPath(path string) bool {
	if !chatMediaPathOK(path) || !filepath.IsLocal(path) || path != filepath.Clean(path) ||
		strings.Contains(path, ":") || !strings.EqualFold(filepath.Ext(path), ".webp") {
		return false
	}
	for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".starscode") {
			return false
		}
	}
	return true
}

func (m *coreModel) chatExportLocked(scope agentScope, id, path string) bool {
	return slices.ContainsFunc(m.agentControl.pending, func(w *agentWrite) bool {
		return w.method() == localipc.MediaExport && sameStarsPath(w.workspace, scope.workspace) &&
			(w.tree == scope.tree && w.step.export.MediaID == id || sameStarsPath(path, w.step.path))
	})
}

// Re-read the exact completed turn and bound object on the same authorized
// connection. Core's media_export owns containment, link and no-replace checks.
func (p *chatMediaPanel) exportImage(m *coreModel) tea.Cmd {
	out, path, c, root := p.outputs[p.focus], p.path, p.media, p.root()
	r := out.ref
	if !chatMediaExportPath(path) || !c.Negotiated().Allows(localipc.MediaExport) || m.chatExportLocked(p.scope, r.MediaID, path) {
		p.note = m.ui().text("目标无效或已有另存待核实，请按 F9 查看", "Invalid path or unverified export. Check F9.")
		return nil
	}
	return p.run(m, m.ui().text("复核绘图轮次和绑定", "Verifying image turn and binding"), nil, func(ctx context.Context) chatMediaMsg {
		items, _, err := root.generated(ctx, c, 0, out.run)
		if err != nil {
			return chatMediaMsg{err: err}
		}
		if len(items) != 1 || items[0] != out {
			return chatMediaMsg{err: localipc.Error{Code: localipc.CodeMediaNotFound}}
		}
		stat, err := c.MediaStat(ctx, localipc.MediaStatParams{Workspace: root.scope.workspace, TreeID: r.TreeID, MediaID: r.MediaID})
		if err == nil && stat != (localipc.MediaStatResult{WorkspaceKey: r.WorkspaceKey, TreeID: r.TreeID, State: "bound",
			MediaID: r.MediaID, MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256}) {
			err = localipc.Error{Code: localipc.CodeMediaNotFound}
		}
		return chatMediaMsg{err: err, apply: func(m *coreModel, p *chatMediaPanel) tea.Cmd {
			if p.outputs[p.focus] != out || p.path != path || m.chatExportLocked(p.scope, r.MediaID, path) {
				p.failure(m.ui().text("原图或目标已变化，未另存", "Image or target changed. Nothing saved."))
				return nil
			}
			params := localipc.MediaExportParams{Workspace: p.scope.workspace, TreeID: p.scope.tree, MediaID: r.MediaID, RelativePath: path}
			meta := localipc.MediaUploadResult{MediaID: r.MediaID, MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256}
			return p.writeMedia(m, params, meta, fmt.Sprintf(m.ui().text("另存生成图 · 轮次起始 #%d", "Save generated image · Turn start #%d"), out.start), &chatMediaStep{path: path, export: meta})
		}}
	})
}
