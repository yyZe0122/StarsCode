package tui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type starMediaPreview struct {
	client    *coreclient.Client
	gen       uint64
	host      string
	gate      localipc.CheckpointParams
	ref       providerapi.MediaRef
	generated bool
	thumbnail *starThumbnail
}

type starMediaClosed struct{}

func (p *starControl) closeMedia() {
	if p.media != nil {
		_ = p.media.client.Close()
		p.media = nil
	}
}

func (p *starControl) mediaCurrent(m *coreModel, v *starMediaPreview) bool {
	return m.canDialStarMedia() && m.gen == v.gen && m.cfg.Workspace == v.host && !v.client.Disconnected() &&
		v.gate.Workspace == p.row.Workspace && v.gate.TreeID == p.row.TreeID &&
		v.client.Negotiated().InstanceID == p.snapshot.InstanceID && m.client.Negotiated().Allows(localipc.GetInteraction) &&
		p.gate != nil && p.input < len(p.gate.Inputs) && p.gate.Inputs[p.input] == *v.gate.Input &&
		p.gate.InteractionID == v.gate.ApprovalID && p.gate.NodeID == v.gate.GateID && p.runID() == v.gate.RunID &&
		p.matchesGate(p.gate, *p.card.detail, false)
}

// The approval lists only media, sorted by input port. The graph pins the
// producing attempt but contains no media IDs. A digest is not an identity.
func (p *starControl) gateMediaRef(refs []providerapi.MediaRef) (providerapi.MediaRef, bool, error) {
	inputs := slices.DeleteFunc(slices.Clone(p.gate.Inputs), func(in workflow.Input) bool { return in.Modality == agentprofile.Text })
	slices.SortFunc(inputs, func(a, b workflow.Input) int { return strings.Compare(a.InputPort, b.InputPort) })
	if len(inputs) != len(refs) {
		return providerapi.MediaRef{}, false, controlConflict
	}
	which := slices.Index(inputs, p.gate.Inputs[p.input])
	if which < 0 {
		return providerapi.MediaRef{}, false, controlConflict
	}
	for i, in := range inputs {
		ref := refs[i]
		source, _ := p.graph().Node(in.NodeID)
		if ref.Validate() != nil || ref.WorkspaceKey != refs[0].WorkspaceKey ||
			source.Kind == workflow.Planet && !ref.IsVideo() && ref.MIME != "image/webp" {
			return providerapi.MediaRef{}, false, controlConflict
		}
		for j, prior := range inputs[:i] {
			same := in.Modality == agentprofile.Video && prior.Modality == agentprofile.Video ||
				prior.NodeID == in.NodeID && prior.AttemptNo == in.AttemptNo
			if same != (ref.MediaID == refs[j].MediaID) || same && ref != refs[j] {
				return providerapi.MediaRef{}, false, controlConflict
			}
		}
	}
	source, _ := p.graph().Node(inputs[which].NodeID)
	return refs[which], source.Kind == workflow.Planet && inputs[which].Modality == agentprofile.Image, nil
}

func (p *starControl) verifyMedia(ctx context.Context, c *coreclient.Client) (providerapi.MediaRef, bool, error) {
	if err := c.CheckWorkflowControlView(ctx, p.row.Workspace, p.snapshot); err != nil {
		return providerapi.MediaRef{}, false, err
	}
	root, err := p.readRoot(ctx, c)
	if err != nil {
		return providerapi.MediaRef{}, false, err
	}
	card, gate, err := p.readCard(ctx, c, root, p.card.key.Pending)
	if err != nil {
		return providerapi.MediaRef{}, false, err
	}
	detail := *card.detail
	refs := detail.Media
	detail.Media = nil
	if gate == nil || !reflect.DeepEqual(gate, p.gate) || !reflect.DeepEqual(&detail, p.card.detail) {
		return providerapi.MediaRef{}, false, controlConflict
	}
	return p.gateMediaRef(refs)
}

func (v *starMediaPreview) load(ctx context.Context) error {
	r := v.ref
	if r.IsVideo() {
		stat, err := v.client.MediaStat(ctx, localipc.MediaStatParams{Workspace: v.gate.Workspace, TreeID: r.TreeID, MediaID: r.MediaID})
		if err != nil {
			return err
		}
		if stat != (localipc.MediaStatResult{WorkspaceKey: r.WorkspaceKey, TreeID: r.TreeID, State: "bound", MediaID: r.MediaID,
			MIME: r.MIME, Bytes: r.Bytes, SHA256: r.SHA256, DurationMS: r.DurationMS}) {
			return controlConflict
		}
		return nil
	}
	data := make([]byte, 0, r.Bytes)
	for len(data) < r.Bytes {
		chunk, err := v.client.MediaRead(ctx, localipc.MediaReadParams{Workspace: v.gate.Workspace, TreeID: r.TreeID, MediaID: r.MediaID,
			Offset: len(data), Length: min(localipc.MaxMediaReadBytes, r.Bytes-len(data))})
		if err != nil {
			return err
		}
		// The wire checks offset, next offset, decoded size and EOF.
		if chunk.Bytes != r.Bytes || chunk.SHA256 != r.SHA256 || chunk.MIME != r.MIME {
			return controlConflict
		}
		data = append(data, chunk.Data...)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != r.SHA256 || providerapi.ValidateImage(r.MIME, data) != nil {
		return controlConflict
	}
	v.thumbnail = decodeStarThumbnail(data)
	return nil
}

func (p *starControl) previewMedia(m *coreModel) tea.Cmd {
	if len(p.gate.Inputs) == 0 || p.gate.Inputs[p.input].Modality == agentprofile.Text {
		p.note = "当前输入不是媒体，按 P 查看文本和差异"
		return nil
	}
	if !m.canDialStarMedia() {
		p.note = starMediaUnavailable
		return nil
	}
	p.card.choice = -1
	v := &starMediaPreview{gen: m.gen, host: m.cfg.Workspace, gate: p.gateParams()}
	v.gate.Input = new(p.gate.Inputs[p.input])
	dial := m.cfg.Redial
	frozen := *p
	return p.query("核对待审媒体和来源", func(ctx context.Context, main *coreclient.Client) starControlReadMsg {
		c, err := main.OpenWorkflowMedia(ctx, dial, localipc.GetInteraction, false)
		if err != nil {
			return starControlReadMsg{err: err}
		}
		v.client = c
		v.ref, v.generated, err = frozen.verifyMedia(ctx, c)
		if err == nil {
			err = v.load(ctx)
		}
		// A gate may have been answered while reading the image.
		if err == nil {
			_, err = readStarGatePreview(ctx, c, v.gate)
		}
		if err != nil {
			_ = c.Close()
			return starControlReadMsg{err: err}
		}
		return starControlReadMsg{media: v}
	})
}

func (p *starControl) mediaPage(b *controlPage) {
	v := p.media
	r := v.ref
	b.title = "人工门 · " + v.gate.GateID + " · " + v.gate.Input.InputPort
	b.keys = "↑↓ 滚动  Esc 返回审批"
	b.note = "仅核对，不会提交审批"
	if r.IsVideo() {
		b.add(fmt.Sprintf("已核对视频元数据 · %.3f 秒", float64(r.DurationMS)/1000), "终端不播放视频，未预览内容，不支持导出。")
	} else if v.thumbnail == nil && r.MIME == "image/webp" {
		b.add("已核对 WebP 字节和摘要。终端无法解码 WebP，未预览内容。请在桌面端查看原图。")
	} else if v.thumbnail == nil {
		b.add("图片字节与摘要已核对。当前解码器不支持或图片过大、损坏，未预览内容。")
	} else {
		b.add(fmt.Sprintf("图片内容 · 灰度缩略图 · %d×%d", v.thumbnail.width, v.thumbnail.height))
		b.lines = append(b.lines, v.thumbnail.lines(b.width)...)
	}
	if v.canExport() {
		b.keys = "S 导出  " + b.keys
		b.add("行星生成图 · S 导出到原工作目录的新文件")
	} else if !r.IsVideo() {
		b.add("种子或未核实为行星生成，不能导出。")
	}
	b.add(v.source(), fmt.Sprintf("%s · %d 字节", r.MIME, r.Bytes), "SHA-256 "+r.SHA256,
		"当前审批 "+v.gate.ApprovalID, "Esc 关闭，返回审批")
	p.identity(b)
}

func (v *starMediaPreview) source() string {
	in := v.gate.Input
	return fmt.Sprintf("%s.%s · 生产尝试 %d → %s.%s [%s]", in.NodeID, in.OutputPort, in.AttemptNo, v.gate.GateID, in.InputPort, in.TypeID)
}
