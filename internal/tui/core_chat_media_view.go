package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (m *coreModel) chatMediaView() tea.View {
	tr := m.ui().text
	p := m.chatMedia.panel
	title, note, hint := tr("普通会话 · 媒体", "Chat · Media"), p.note, tr("A 添加  ↑↓ 选择  X 移除  D 绘图  V 历史视频  K 跳过  G 生成图  Esc 返回", "A add  ↑↓ select  X remove  D draw  V videos  K skip  G images  Esc back")
	switch {
	case !p.current(m):
		title, note, hint = tr("授权或目标已失效", "Permissions or target expired"), tr("Esc 返回，F9 核实在途请求", "Esc back, F9 verify pending requests"), tr("Esc 返回", "Esc back")
	case p.query != nil:
		title, note, hint = p.query.label, tr("已受理的操作不会撤回", "Accepted actions remain in effect"), tr("Esc 停止后续步骤", "Esc stop further steps")
	case p.editingPath():
		title, hint = tr("输入本地文件绝对路径", "Enter an absolute local file path"), tr("Enter 核对  Ctrl+U 清空  Esc 返回", "Enter review  Ctrl+U clear  Esc back")
		if p.page == "save" {
			title = tr("输入项目内新 WebP 相对路径", "Enter a new WebP path relative to the project")
		}
	case p.page == "outputs":
		title, hint = tr("本树 · 成功生成的图片", "Generated images in this tree"), tr("↑↓ 选择  S 另存  N 更早  R 最新  Esc 返回", "↑↓ select  S save as  N older  R latest  Esc back")
	case p.page == "send" || p.page == "history" || p.page == "export":
		title, hint = tr("核对目标、范围与费用", "Review recipient, scope and costs"), tr("→ 选择确认  ↑↓ 滚动  Esc 返回", "→ select confirm  ↑↓ scroll  Esc back")
		if p.armed {
			hint = tr("Enter 确认  ← 取消选择  Esc 返回", "Enter confirm  ← deselect  Esc back")
		}
	}
	rows, height := m.chatMediaRows(p), max(1, m.height-3)
	start := min(p.scroll, max(0, len(rows)-height))
	if len(rows) > height {
		title = fmt.Sprintf("%d/%d PgUp/PgDn · %s", start+1, len(rows), title)
	}
	lines := []string{m.panelTitle(ansi.Truncate(title, m.width, "…"))}
	lines = append(lines, rows[start:min(start+height, len(rows))]...)
	for len(lines) < height+1 {
		lines = append(lines, "")
	}
	lines = append(lines, caution.Render(ansi.Truncate(starText(note), m.width, "…")), accent.Render(ansi.Truncate(hint, m.width, "…")))
	content := strings.Join(lines[:min(m.height, len(lines))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	v := tea.NewView(content)
	v.AltScreen, v.KeyboardEnhancements.ReportEventTypes = true, true
	return v
}

func (m *coreModel) chatMediaRows(p *chatMediaPanel) []string {
	tr := m.ui().text
	if !p.current(m) {
		if p.page == "expired" {
			return m.starsWrap(p.note)
		}
		return m.starsWrap(tr("已停止后续步骤。Esc 返回，F9 核实在途请求。", "Further steps stopped. Esc back, F9 verify pending requests."))
	}
	if p.query != nil {
		lines := []string{p.query.label, tr("Esc 停止后续步骤。待核实写入保留在 F9。", "Esc stops further steps. Unverified writes stay in F9.")}
		if t := p.send; t != nil && t.index < len(p.draft.files) {
			lines = append(lines, p.fileLines(t.index)...)
		}
		return m.starsWrap(lines...)
	}
	if p.editingPath() {
		help := tr("Enter 只读原件、核对格式和摘要，发送前不上传。", "Enter checks the original file, format and digest locally. Nothing uploads until send confirmation.")
		if p.page == "save" {
			help = tr("例如 images/result.webp，父目录必须已存在。Enter 只打开确认页。", "Example images/result.webp. The parent folder must exist. Enter opens review only.")
		}
		return append([]string{coreAnswerEditorText(p.editor, m.width)}, m.starsWrap(help, tr("Ctrl+U 清空 · Esc 取消", "Ctrl+U clear · Esc cancel"))...)
	}
	lines := []string{tr("项目 ", "Project ") + starText(p.scope.workspace)}
	if p.scope.tree == "" {
		lines = append(lines, tr("新建普通会话", "New chat"))
	} else {
		lines = append(lines, tr("树 ", "Tree ")+p.scope.tree)
	}
	if p.page != "draft" {
		lines = append(lines, tr("实例 ", "Instance ")+p.main.Negotiated().InstanceID)
		if p.head > 0 {
			lines = append(lines, fmt.Sprintf(tr("最新轮 %s · 截至 #%d", "Latest turn %s · Through #%d"), p.turn.RunID, p.head))
		}
	}
	switch p.page {
	case "draft":
		d := p.draft
		lines = append(lines, tr("A 按路径添加 · ↑↓ 或 Tab 切换 · X 移除 · G 查看生成图", "A add by path · ↑↓ or Tab select · X remove · G generated images"),
			fmt.Sprintf(tr("D 按需绘图 %s · V 历史视频 %s · K 跳过旧媒体 %s", "D drawing %s · V video history %s · K skip old media %s"), m.ui().on(d.draw), m.ui().on(d.video), m.ui().on(d.skip)),
			tr("D、V 可为纯文字轮申请 media。附加文件也需要同一组权限，无法分开授权绘图和历史视频。", "D and V can request media access on text-only turns. Attachments require the same permissions. Drawing and video history cannot be authorized separately."),
			tr("选择只留在本窗口。Esc 返回正文，Enter 核对发送，确认后才上传。", "Selections stay in this window. Esc back to draft. Enter to review. Upload only after confirmation."),
			tr("PNG/JPEG/WebP 每张最多 10 MiB，或一个 MP4/WebM ≤ 8 MiB、60 秒。具体以接收模型和 Core 核验为准。", "PNG/JPEG/WebP up to 10 MiB each, or one MP4/WebM up to 8 MiB and 60 seconds. Model and Core limits apply."))
		if note := m.chatMediaTurnProblem(m.selections[p.scope.tree]); note != "" {
			lines = append(lines, note)
		}
		if len(d.files) > 0 {
			lines = append(lines, p.fileLines(p.focus)...)
		}
	case "history":
		lines = append(lines, tr("只读核对本树各页生成图引用，在同一实例另行协商 media。不会读取图片内容、写文件或向模型发送。", "Read generated image references in this tree using separate media access on the same instance. No image data read, file writes or model calls."))
	case "outputs", "export":
		if p.page == "outputs" {
			lines = append(lines, fmt.Sprintf(tr("仅本页成功的普通轮次 · %d 张 · ↑↓ 或 Tab 切换 · R 返回最新", "Successful chat turns on this page · %d images · ↑↓ or Tab select · R latest"), len(p.outputs)))
			if p.before > 0 {
				lines = append(lines, tr("N 查看更早轮次", "N earlier turns"))
			} else {
				lines = append(lines, tr("已到最早轮次", "Earliest turn reached"))
			}
			if !p.media.Negotiated().Allows(localipc.MediaExport) {
				lines = append(lines, tr("未获另存权限", "Export permission unavailable"))
			} else if len(p.outputs) > 0 {
				lines = append(lines, tr("S 输入项目内相对路径另存", "S save to a relative project path"))
			}
		} else {
			lines = append(lines, tr("确认在上述项目内新建文件", "Create a new file in the project above"), p.path, tr("仅写入本图。禁止覆盖、跨目录越界、链接或新建父目录。", "Write only this image. No overwrite, project escape, links or creation of parent folders."))
		}
		if len(p.outputs) > 0 {
			o := p.outputs[p.focus]
			lines = append(lines, fmt.Sprintf(tr("%d/%d · #%d–%d · 轮 %s", "%d/%d · #%d–%d · Turn %s"), p.focus+1, len(p.outputs), o.start, o.end, o.run),
				fmt.Sprintf(tr("%s · %d 字节 · %s", "%s · %d bytes · %s"), o.ref.MIME, o.ref.Bytes, o.ref.MediaID), "SHA-256 "+o.ref.SHA256)
		}
	case "send":
		lines = append(lines, p.sendLines()...)
	}
	if p.note != "" && ansi.StringWidth(p.note) > m.width {
		lines = append(lines, starText(p.note))
	}
	return m.starsWrap(lines...)
}

func (p *chatMediaPanel) fileLines(index int) []string {
	tr := p.lang.text
	f := p.draft.files[index]
	state := tr("本机原件，尚未上传", "Local original, not uploaded")
	switch {
	case f.invalid || f.instance != p.main.Negotiated().InstanceID:
		state = tr("已失效，请移除后重选", "Expired. Remove and reselect.")
	case f.mediaID != "":
		state = tr("原暂存已确认，发送前须复核有效期和归属", "Staging confirmed. Recheck expiration and ownership before sending.")
	case f.uploadID != "":
		state = fmt.Sprintf(tr("原分片已确认 %d/%d 字节，续传前须核对原件", "Confirmed %d/%d bytes. Verify original before resuming."), f.offset, f.meta.Bytes)
	}
	info := fmt.Sprintf(tr("%s · %d 字节", "%s · %d bytes"), f.meta.MIME, f.meta.Bytes)
	if f.width > 0 {
		info += fmt.Sprintf(" · %d×%d", f.width, f.height)
	}
	if f.duration > 0 {
		info += fmt.Sprintf(tr(" · %d 毫秒", " · %d ms"), f.duration)
	} else if f.video() {
		info += tr(" · 提交分片时核验容器、轨道和时长", " · Container, tracks and duration verified at upload commit")
	}
	return []string{fmt.Sprintf(tr("附件 %d/%d · %s", "Attachment %d/%d · %s"), index+1, len(p.draft.files), state), f.path, info, "SHA-256 " + f.meta.SHA256}
}

func (p *chatMediaPanel) sendLines() []string {
	tr := p.lang.text
	t, d := p.send, p.draft
	target, params := t.target, t.params
	lines := []string{tr("接收方 ", "Recipient ") + target.driver + " · " + target.model,
		fmt.Sprintf(tr("发送全部正文 %d 字节及下列 %d 个原件。可能调用工具、使用项目内容并计费。", "Send all %d bytes of text and %d original files below. Tools and project content may be used. Charges may apply."), len(params.Input), len(d.files))}
	if params.Role != nil {
		lines = append(lines, tr("职责 ", "Role ")+starText(*params.Role))
	} else if p.scope.tree != "" {
		lines = append(lines, tr("原职责 ", "Original role ")+starText(p.binding.selection.Role))
	}
	if params.Mode != nil {
		lines = append(lines, tr("模式 ", "Mode ")+starText(*params.Mode))
	}
	for _, v := range t.selection.modelOptions(p.lang) {
		lines = append(lines, starText(v))
	}
	if d.needsMedia() {
		lines = append(lines, tr("确认后在同一 Core 另行协商 media，按顺序暂存后整批发轮。暂存约 10 分钟，绑定后随会话保留。", "After confirmation, negotiate media with the same Core, stage in order and submit one turn. Staging lasts about 10 minutes. Bound media stays with the session."))
		if p.scope.tree == "" && target.driver != providerconfig.ACPDriver {
			lines = append(lines, tr("首轮授权会影响后续绘图上限。注册了绘图工具的官方会话，之后续聊也须协商 media。", "Initial authorization limits future drawing. Official sessions with a registered drawing tool require media on subsequent turns."))
		}
		if target.driver == providerconfig.ACPDriver {
			lines = append(lines, tr("未探测 ACP 能力，是否支持图片由实际握手核验。", "ACP capabilities have not been probed. Image support is checked at handshake."))
		}
		if d.draw {
			lines = append(lines, tr("已选择按需绘图。是否调用由主模型和实际权限决定，可能仅回复文字。", "Drawing requested. The main model and permissions determine actual use. You may get a text-only reply."))
		}
		if target.driver != providerconfig.ACPDriver && (len(d.files) == 0 || !d.files[0].video()) {
			if p.scope.tree != "" {
				lines = append(lines, tr("续聊沿用首次授权及冻结的绘图接收方，终端无法读取该绑定。无法确认时请取消。", "Follow-ups retain original permissions and drawing recipient. The terminal cannot read this binding. Cancel if unsure."))
			} else if target.drawing != "" {
				lines = append(lines, tr("绘图接收方 ", "Drawing recipient ")+target.drawing)
			}
			if p.scope.tree != "" || target.drawing != "" {
				lines = append(lines, tr("media 也授权按需绘图，即使 D 关闭。含视频的轮次不能绘图。绘图可额外计费一次，发送模型编写的指令，恰有一张新图时还可能用作参考图。", "Media also allows drawing with D off. Video turns exclude drawing. One extra charge may apply. Drawing sends model-written instructions and may use a single new image as reference."))
			}
		}
	}
	switch {
	case d.skip:
		lines = append(lines, tr("本轮明确跳过历史图片和视频，保留文字历史。不删除旧记录，仍核验全部新附件。", "Skip previous images and videos this turn. Retain text history and old records. All new files are still checked."))
	case p.scope.tree != "" && target.driver == driver.NativeID:
		lines = append(lines, tr("允许回放原绑定的历史图片和视频。需要回放视频时不能绘图。仅文字追问时 Core 可跳过不兼容或超限的旧媒体。", "The original binding can replay prior images and videos. Video replay excludes drawing. Core may skip incompatible or oversized old media on text-only follow-ups."))
		if d.video {
			lines = append(lines, tr("已申请历史视频回放，无法保证历史中有可用视频。", "Video replay requested. Available history may contain no playable videos."))
		}
	case p.scope.tree != "":
		lines = append(lines, tr("原后端管理自己的历史记录。", "The original backend manages its own history."))
	}
	for i := range d.files {
		lines = append(lines, p.fileLines(i)...)
	}
	return lines
}
