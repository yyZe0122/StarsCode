package tui

import (
	"context"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Keep the file identity separate from its display label. A checkpoint
// preview never identifies a line in the current working directory.
type inspectPatch struct {
	entry       localipc.DiffEntry
	group, text string
}

func (l uiLanguage) gitGroup(group string) string {
	if group == "已暂存" {
		return l.text(group, "Staged")
	}
	return l.text(group, "Unstaged")
}

func (q inspectQuery) diff(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, error) {
	page, _, err := q.readDiff(ctx, c, workspace, tree)
	return page, err
}

func (q inspectQuery) readDiff(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, inspectPatch, error) {
	p := inspectPage{title: q.lang.text("全目录差异", "Workspace diff"), note: q.lang.text("含任务前已有改动，无法判断本任务归属", "Includes pre-existing changes. Attribution to this task is unknown."), empty: q.lang.text("当前工作目录没有 Git 改动", "No Git changes in this workspace")}
	var patch inspectPatch
	var preview *localipc.DiffPreview
	var selected string
	add := func(label, id string) {
		item := inspectItem{label: label, body: label + q.lang.text("\n此条目仅列出路径和状态，Core 未提供可预览内容", "\nPath and status only. Core supplied no preview.")}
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
			return inspectPage{}, inspectPatch{}, err
		}
		d := r.WorkspaceDiff
		if d.Truncated {
			p.title += q.lang.text(" · 清单已截断", " · List truncated")
			p.empty = q.lang.text("清单已截断", "List truncated")
		}
		group := func(name string, entries []localipc.DiffEntry) {
			for _, e := range entries {
				add(q.lang.gitGroup(name)+" "+e.Status+" · "+e.Path, e.EntryID)
				if q.entry != "" && e.EntryID == q.entry {
					patch.entry, patch.group = e, name
				}
			}
		}
		group("已暂存", d.Staged)
		group("未暂存", d.Unstaged)
		for _, path := range d.Untracked {
			add(q.lang.text("未跟踪 · ", "Untracked · ")+path, "")
		}
		preview = d.Preview
	} else {
		req := localipc.CheckpointParams{Workspace: workspace, TreeID: tree, RunID: q.run, HeadSeq: q.head, Offset: int(q.offset), EntryID: q.entry}
		r, err := c.TurnDiff(ctx, req)
		if err != nil {
			return inspectPage{}, inspectPatch{}, err
		}
		d := r.Checkpoint.Diff
		p.title = fmt.Sprintf(q.lang.text("轮次 #%d 差异 · %s", "Turn #%d diff · %s"), q.admission, d.Kind)
		p.note = q.lang.text("检查点之间的变化，可能含其他进程写入", "Changes between checkpoints may include other processes.")
		p.empty = q.lang.text("本轮检查点未记录文件变化", "No changes recorded between these checkpoints")
		if d.Kind == "unavailable" {
			p.empty = q.lang.text("该轮检查点不可用", "Checkpoint unavailable")
		}
		if d.Kind == "native_fallback" {
			p.note = q.lang.text("仅覆盖原生工具记录的文件", "Only files recorded by Native tools")
		}
		for _, e := range d.Entries {
			label := fmt.Sprintf("%s +%d −%d · %s", e.Status, e.Additions, e.Deletions, e.Path)
			if e.Binary {
				label += q.lang.text(" · 二进制", " · Binary")
			}
			if e.TooLarge {
				label += q.lang.text(" · 过大", " · Too large")
			}
			add(label, e.EntryID)
		}
		preview, p.next = d.Preview, int64(d.NextOffset)
	}
	if q.entry != "" {
		// The wire binds the preview to its entry ID. Resolve its label
		// from the new listing, never from a stale row number.
		if selected == "" || preview == nil || preview.EntryID != q.entry {
			return inspectPage{}, inspectPatch{}, localipc.Error{Code: "diff_stale"}
		}
		text := preview.Text
		switch preview.Kind {
		case "text":
			if q.method == localipc.WorkspaceDiff {
				patch.text = text
			}
		case "binary":
			text = q.lang.text("二进制文件，不显示正文", "Binary file. Content hidden.")
		case "metadata":
			text = q.lang.text("仅元数据变化", "Metadata only")
		case "too_large":
			text = q.lang.text("文件或补丁过大，无法预览", "File or patch too large for preview")
		}
		p.full, p.next = true, 0
		p.items = []inspectItem{{body: selected + "\n" + p.note + "\n" + text}}
	}
	return p, patch, nil
}
