package tui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type chatMediaFile struct {
	path, instance                  string
	meta                            localipc.MediaUploadResult
	width, height                   int
	uploadID, mediaID, workspaceKey string
	offset                          int
	duration                        int64
	invalid                         bool
}

func (f *chatMediaFile) video() bool { return (providerapi.MediaRef{MIME: f.meta.MIME}).IsVideo() }

func chatMediaPathOK(path string) bool {
	return path != "" && len(path) <= 4096 && utf8.ValidString(path) && !starUnsafe(path, false) && !starSensitive(path)
}

func readChatMediaFile(path string) (chatMediaFile, []byte, error) {
	invalid := localipc.Error{Code: localipc.CodeInvalidMedia}
	if !chatMediaPathOK(path) || !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") ||
		strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
		return chatMediaFile{}, nil, invalid
	}
	mime := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
		".mp4": "video/mp4", ".webm": "video/webm"}[strings.ToLower(filepath.Ext(path))]
	f := chatMediaFile{path: path, meta: localipc.MediaUploadResult{MIME: mime}}
	limit := providerapi.MaxInputImageBytes
	if f.video() {
		limit = providerapi.MaxVideoBytes
	}
	info, err := os.Stat(path)
	if mime == "" || err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > int64(limit) {
		return chatMediaFile{}, nil, invalid
	}
	file, err := os.Open(path)
	if err != nil {
		return chatMediaFile{}, nil, invalid
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || int64(len(data)) != info.Size() {
		return chatMediaFile{}, nil, invalid
	}
	switch mime {
	case "video/mp4":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return chatMediaFile{}, nil, invalid
		}
	case "video/webm":
		if !bytes.HasPrefix(data, []byte{0x1a, 0x45, 0xdf, 0xa3}) || !bytes.Contains(data[:min(len(data), 4096)], []byte("webm")) {
			return chatMediaFile{}, nil, invalid
		}
	default:
		if providerapi.ValidateInputImage(mime, data) != nil {
			return chatMediaFile{}, nil, invalid
		}
		if mime != "image/webp" {
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || "image/"+format != mime || cfg.Width <= 0 || cfg.Height <= 0 {
				return chatMediaFile{}, nil, invalid
			}
			f.width, f.height = cfg.Width, cfg.Height
		}
	}
	f.meta.Bytes, f.meta.SHA256 = len(data), fmt.Sprintf("%x", sha256.Sum256(data))
	return f, data, nil
}

func (p *chatMediaPanel) selectFile(m *coreModel, path string) tea.Cmd {
	return p.run(m, m.ui().text("只读本机原件", "Reading local original"), nil, func(context.Context) chatMediaMsg {
		f, _, err := readChatMediaFile(path)
		return chatMediaMsg{apply: func(m *coreModel, p *chatMediaPanel) tea.Cmd {
			files := p.draft.files
			switch {
			case err != nil:
				p.note = m.ui().text("请核对本机绝对路径、格式、大小和读取权限", "Check the absolute path, format, size and read permissions.")
				return nil
			case len(files) >= providerapi.MaxImagesPerTurn || len(files) > 0 && (f.video() || files[0].video()):
				p.note = m.ui().text("每轮仅可附多张图片或一个视频，不能混用", "Attach images or a single video per turn. Do not mix them.")
				return nil
			case slices.ContainsFunc(files, func(old *chatMediaFile) bool { return sameStarsPath(old.path, path) }):
				p.note = m.ui().text("已选此文件，要重选请先移除原项", "File already selected. Remove it before selecting again.")
				return nil
			case f.video() && p.draft.draw || !f.video() && p.draft.video:
				p.note = m.ui().text("请先关闭与该附件冲突的绘图或历史视频选项", "Turn off drawing or video history if it conflicts with this file.")
				return nil
			}
			f.instance = p.main.Negotiated().InstanceID
			p.draft.files = append(files, &f)
			m.saveChatMedia(p)
			p.page, p.editor, p.focus, p.scroll = "draft", coreAnswerEditor{}, len(files), 0
			p.note = m.ui().text("已附加，发送并确认后才上传", "Attached. Upload starts only after send confirmation.")
			return nil
		}}
	})
}

// Read a fresh copy after authorization. A partly uploaded file resumes
// only from the exact offset acknowledged by the original Core.
func (f chatMediaFile) read() ([]byte, error) {
	got, data, err := readChatMediaFile(f.path)
	if err != nil || got.meta != f.meta {
		return nil, localipc.Error{Code: localipc.CodeInvalidMedia}
	}
	return data, nil
}

func (f *chatMediaFile) nextUpload(scope agentScope, data []byte, l uiLanguage) (any, string) {
	ws, tree, meta := scope.workspace, scope.tree, f.meta
	mime := meta.MIME
	if f.video() {
		mime = ""
	}
	switch {
	case !f.video() && meta.Bytes <= providerapi.MaxImageBytes:
		return localipc.MediaUploadParams{Workspace: ws, TreeID: tree, MIME: mime, Data: data}, l.text("暂存图片", "Stage image")
	case f.uploadID == "":
		return localipc.MediaUploadBeginParams{Workspace: ws, TreeID: tree, MIME: meta.MIME, Bytes: meta.Bytes, SHA256: meta.SHA256}, l.text("开始分片", "Begin chunked upload")
	case f.offset < meta.Bytes:
		end := min(f.offset+localipc.MaxMediaUploadChunkBytes, meta.Bytes)
		return localipc.MediaUploadChunkParams{Workspace: ws, TreeID: tree, MIME: mime, UploadID: f.uploadID,
			Offset: f.offset, Data: data[f.offset:end]}, fmt.Sprintf(l.text("上传 %d–%d / %d 字节", "Upload %d–%d / %d bytes"), f.offset+1, end, meta.Bytes)
	default:
		return localipc.MediaUploadCommitParams{Workspace: ws, TreeID: tree, UploadID: f.uploadID, MIME: mime}, l.text("核实并暂存", "Verify and stage")
	}
}

func (f *chatMediaFile) accept(v coreclient.ChatMediaResult) {
	switch {
	case v.MediaID != "":
		f.mediaID, f.duration = v.MediaID, v.DurationMS
	case v.UploadID != "":
		f.uploadID = v.UploadID
	default:
		f.offset = v.NextOffset
	}
}

func (f chatMediaFile) stat(ctx context.Context, c *coreclient.Client, s agentScope, key string) (string, error) {
	got, err := c.MediaStat(ctx, localipc.MediaStatParams{Workspace: s.workspace, TreeID: s.tree, MediaID: f.mediaID})
	if err != nil {
		return "", err
	}
	if got.WorkspaceKey == "" || key != "" && got.WorkspaceKey != key ||
		f.workspaceKey != "" && got.WorkspaceKey != f.workspaceKey || got.TreeID != s.tree ||
		got.State != "staged" || got.MediaID != f.mediaID || got.MIME != f.meta.MIME ||
		got.Bytes != f.meta.Bytes || got.SHA256 != f.meta.SHA256 || got.DurationMS != f.duration {
		return "", localipc.Error{Code: localipc.CodeMediaNotFound}
	}
	return got.WorkspaceKey, nil
}
