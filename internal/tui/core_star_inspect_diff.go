package tui

import (
	"context"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (q inspectQuery) diff(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, error) {
	p := inspectPage{title: "全目录差异", note: "含任务前已有改动，无法判断本任务归属", empty: "当前工作目录没有 Git 改动"}
	var preview *localipc.DiffPreview
	var selected string
	add := func(label, id string) {
		item := inspectItem{label: label, body: label + "\n此条目仅列出路径和状态，Core 未提供可预览内容"}
		if id != "" {
			next := q
			next.entry = id
			item.open = &next
			if id == q.entry {
				selected = label
			}
		}
		p.items = append(p.items, item)
	}
	if q.method == localipc.WorkspaceDiff {
		r, err := c.WorkspaceDiff(ctx, localipc.WorkspaceDiffParams{Workspace: workspace, EntryID: q.entry})
		if err != nil {
			return inspectPage{}, err
		}
		d := r.WorkspaceDiff
		if d.Truncated {
			p.title += " · 清单已截断"
			p.empty = "清单已截断"
		}
		for _, e := range d.Staged {
			add("已暂存 "+e.Status+" · "+e.Path, e.EntryID)
		}
		for _, e := range d.Unstaged {
			add("未暂存 "+e.Status+" · "+e.Path, e.EntryID)
		}
		for _, path := range d.Untracked {
			add("未跟踪 · "+path, "")
		}
		preview = d.Preview
	} else {
		req := localipc.CheckpointParams{Workspace: workspace, TreeID: tree, RunID: q.run, HeadSeq: q.head, Offset: int(q.offset), EntryID: q.entry}
		r, err := c.TurnDiff(ctx, req)
		if err != nil {
			return inspectPage{}, err
		}
		d := r.Checkpoint.Diff
		p.title = fmt.Sprintf("轮次 #%d 差异 · %s", q.admission, d.Kind)
		p.note = "检查点之间的变化，可能含其他进程写入"
		p.empty = "本轮检查点未记录文件变化"
		if d.Kind == "unavailable" {
			p.empty = "该轮检查点不可用"
		}
		if d.Kind == "native_fallback" {
			p.note = "仅覆盖原生工具记录的文件"
		}
		for _, e := range d.Entries {
			label := fmt.Sprintf("%s +%d −%d · %s", e.Status, e.Additions, e.Deletions, e.Path)
			if e.Binary {
				label += " · 二进制"
			}
			if e.TooLarge {
				label += " · 过大"
			}
			add(label, e.EntryID)
		}
		preview, p.next = d.Preview, int64(d.NextOffset)
	}
	if q.entry != "" {
		// The wire binds the preview to its entry ID. Resolve its label
		// from the new listing, never from a stale row number.
		if selected == "" || preview == nil || preview.EntryID != q.entry {
			return inspectPage{}, localipc.Error{Code: "diff_stale"}
		}
		text := preview.Text
		switch preview.Kind {
		case "binary":
			text = "二进制文件，不显示正文"
		case "metadata":
			text = "仅元数据变化"
		case "too_large":
			text = "文件或补丁过大，无法预览"
		}
		p.full, p.next = true, 0
		p.items = []inspectItem{{body: selected + "\n" + p.note + "\n" + text}}
	}
	return p, nil
}
