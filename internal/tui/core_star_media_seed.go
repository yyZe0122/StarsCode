package tui

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Drafts only retain the local selection and its fingerprint, never the
// image, video, or a staged ID which could expire or belong to another tree.
type starSeed struct {
	path string
	port workflow.Port
	meta localipc.MediaUploadResult
}

func (p *starChain) seedPort() workflow.Port {
	for _, n := range p.detail.Workflow.Nodes {
		if n.Kind == workflow.Star {
			for _, port := range n.Outputs {
				if port.Modality != agentprofile.Text {
					return port
				}
			}
		}
	}
	return workflow.Port{}
}

func readStarSeed(path string, port workflow.Port) (starSeed, []byte, error) {
	invalid := localipc.Error{Code: localipc.CodeInvalidMedia}
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") || starUnsafe(path, false) || starSensitive(path) {
		return starSeed{}, nil, invalid
	}
	mime := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".mp4": "video/mp4", ".webm": "video/webm"}[strings.ToLower(filepath.Ext(path))]
	limit := providerapi.MaxImageBytes
	switch {
	case port.Modality == agentprofile.Video && (providerapi.MediaRef{MIME: mime}).IsVideo():
		limit = providerapi.MaxVideoBytes
	case port.Modality == agentprofile.Image && providerapi.IsImageMIME(mime):
	default:
		return starSeed{}, nil, invalid
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > int64(limit) {
		return starSeed{}, nil, invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return starSeed{}, nil, invalid
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || int64(len(data)) != info.Size() {
		return starSeed{}, nil, invalid
	}
	// Core validates the video track, container and duration at commit.
	switch mime {
	case "video/mp4":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return starSeed{}, nil, invalid
		}
	case "video/webm":
		if !bytes.HasPrefix(data, []byte{0x1a, 0x45, 0xdf, 0xa3}) || !bytes.Contains(data[:min(len(data), 4096)], []byte("webm")) {
			return starSeed{}, nil, invalid
		}
	default:
		if providerapi.ValidateImage(mime, data) != nil {
			return starSeed{}, nil, invalid
		}
	}
	return starSeed{path: path, port: port, meta: localipc.MediaUploadResult{MIME: mime, Bytes: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}, data, nil
}

func (s starSeed) read() ([]byte, error) {
	if s.path == "" {
		return nil, nil
	}
	got, data, err := readStarSeed(s.path, s.port)
	if err != nil || got != s {
		return nil, localipc.Error{Code: localipc.CodeInvalidMedia}
	}
	return data, nil
}

const starMediaUnavailable = "需要持久 Core 和同一实例的 media 专用连接，当前不可用"

func (m *coreModel) canDialStarMedia() bool {
	return m.cfg.Persistent && m.cfg.Redial != nil && m.client.Negotiated().Mode == localipc.ModePersistent &&
		m.client.Negotiated().Allows(localipc.WorkflowView) && !m.client.Disconnected()
}

func (p *starChain) mediaIssue(m *coreModel) string {
	port := p.seedPort()
	if port.PortID == "" && !p.startParams().MediaOutput && p.draft.seed.path == "" {
		return ""
	}
	if !m.canDialStarMedia() {
		return starMediaUnavailable
	}
	if port != p.draft.seed.port || port.PortID != "" && p.draft.seed.path == "" {
		return "A 选择匹配的媒体种子 · " + graphPortText(port)
	}
	return ""
}

func (p *starChain) mediaLines() []string {
	var rows []string
	g := p.detail.Workflow
	for _, n := range g.Nodes {
		for _, port := range n.Outputs {
			if port.Modality == agentprofile.Text {
				continue
			}
			purpose := "转交原视频"
			if n.Kind == workflow.Star {
				purpose = "只转交种子"
				limit := "PNG/JPEG/WebP ≤512 KiB"
				if port.Modality == agentprofile.Video {
					limit = "MP4/WebM ≤8 MiB、60 秒，Core 分片提交时终验"
					rows = append(rows, "接收视频的行星须允许视频输入，使用已启用 videoInput 的 Native Gemini 模型。")
				}
				rows = append(rows, "A 选一件种子 · X 移除 · "+limit)
				if seed := p.draft.seed; seed.path != "" {
					rows = append(rows, fmt.Sprintf("%s · %d 字节 · %s", seed.meta.MIME, seed.meta.Bytes, seed.path), "SHA-256 "+seed.meta.SHA256)
				}
			} else if port.Modality == agentprofile.Image {
				purpose = "行星绘图，可能额外计费"
			}
			rows = append(rows, n.NodeID+" "+purpose+" · "+graphPortText(port))
			for _, edge := range g.Edges {
				if edge.Kind == workflow.Artifact && edge.From == n.NodeID && edge.OutputPort == port.PortID {
					to := g.Nodes[graphNodeIndex(g, edge.To)]
					rows = append(rows, "接收"+starsKind(to.Kind)+" · "+graphEdgeText(edge))
				}
			}
		}
	}
	if len(rows) > 0 {
		action := "启动"
		if p.draft.seed.path != "" {
			action = "上传所选种子并启动"
		}
		rows = append(rows, "确认后才在群星专用连接核验 media 权限、"+action+"。预检不上传，不调用模型。")
	}
	return rows
}
