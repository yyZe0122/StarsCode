package tui

import (
	"context"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (v *starMediaPreview) canExport() bool {
	return v.generated && v.ref.MIME == "image/webp" && v.client.Negotiated().Allows(localipc.MediaExport)
}

func (p *starControl) mediaKey(m *coreModel, key string) {
	if key == "f6" {
		m.stars.controls.close()
		return
	}
	if key == "s" || key == "S" {
		if p.media.canExport() {
			p.edit = controlOption{op: "export", label: "导出生成图 · 新文件相对路径", max: 4096}
			p.editor = &coreAnswerEditor{}
			p.scroll, p.note = 0, ""
		}
		return
	}
	p.move(m, key)
}

func (p *starControl) reviewExport(path string) {
	v := p.media
	path = filepath.FromSlash(path)
	if !v.canExport() || !controlText(path, p.edit.max) || starUnsafe(path, false) || !filepath.IsLocal(path) ||
		path != filepath.Clean(path) || path == "." || strings.Contains(path, ":") {
		p.note = "请输入工作目录下的新文件相对路径"
		return
	}
	p.editor = nil
	p.confirm(controlReview{label: "导出行星生成图", params: localipc.MediaExportParams{Workspace: p.row.Workspace,
		TreeID: p.row.TreeID, MediaID: v.ref.MediaID, RelativePath: path},
		detail: []string{"写入工作目录 " + p.row.Workspace, "新文件 " + path, v.source(), "SHA-256 " + v.ref.SHA256,
			"保存原始 WebP，不覆盖现有文件，不提交审批。"}})
}

// Revalidate the pending interaction and exact producing attempt on the
// preview connection. media_export only accepts tree, media ID and path.
func (p *starControl) commitExport(params localipc.MediaExportParams) tea.Cmd {
	v := p.media
	if !v.canExport() || params.Workspace != p.row.Workspace || params.TreeID != p.row.TreeID || params.MediaID != v.ref.MediaID {
		p.show("expired")
		return nil
	}
	frozen := *p
	return p.query("复核待审生成图和导出权限", func(ctx context.Context, _ *coreclient.Client) starControlReadMsg {
		ref, generated, err := frozen.verifyMedia(ctx, v.client)
		if err == nil && (!generated || ref != v.ref) {
			err = controlConflict
		}
		if err == nil {
			_, err = readStarGatePreview(ctx, v.client, v.gate)
		}
		return starControlReadMsg{err: err, apply: func(m *coreModel, p *starControl) tea.Cmd {
			if p.media != v || !v.canExport() {
				return nil
			}
			a, err := v.client.PrepareWorkflowMedia(params, localipc.MediaUploadResult{MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256})
			if err != nil {
				p.note = "当前路径或导出授权无效，未提交"
				return nil
			}
			w := &starControlWrite{media: a, mediaClient: v.client, workspace: params.Workspace, tree: params.TreeID, run: p.runID(),
				pending: v.gate.ApprovalID, seq: p.snapshot.StateSeq, label: "导出行星生成图", target: v.source() + " · " + params.RelativePath + " · SHA-256 " + v.ref.SHA256}
			p.media = nil // Transfer the verified connection to this single write.
			controls := &m.stars.controls
			controls.pending = append(controls.pending, w)
			m.openControlReceipt(w)
			return controls.panel.write(m, false)
		}}
	})
}

func (w *starControlWrite) key() localipc.GetCommandReceiptParams {
	if w.media != nil {
		return w.media.Key()
	}
	return w.attempt.Key()
}

func (w *starControlWrite) export(ctx context.Context, job *starControlWriteJob, dial coreclient.Redial) error {
	if !job.check {
		defer w.mediaClient.Close()
		_, err := w.media.WriteOnce(ctx)
		return err
	}
	c, err := job.client.OpenWorkflowMedia(ctx, dial, localipc.MediaExport, true)
	if err != nil {
		return localipc.Error{Code: localipc.CodeRunUnresolved}
	}
	defer c.Close()
	return c.CheckWorkflowMedia(ctx, w.media)
}
