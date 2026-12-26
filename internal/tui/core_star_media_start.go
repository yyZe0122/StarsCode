package tui

import (
	"context"
	"fmt"
	"reflect"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// The verified bytes travel between consecutive commands, never into a
// receipt or draft. Each step waits for Update to authorize the next one.
type starMediaStart struct {
	client            *coreclient.Client
	params            localipc.WorkflowStartParams
	seed              starSeed
	data              []byte
	offset            int
	uploadID, mediaID string
	launch            *chainLaunch
}

func (p *starChain) prepareMediaStart(m *coreModel, params localipc.WorkflowStartParams) tea.Cmd {
	dial, seed, report := m.cfg.Redial, p.reviewedSeed, p.report
	p.show("prepare")
	return p.read(m, "核对媒体授权、原件与本次方案", func(ctx context.Context, main *coreclient.Client) chainMsg {
		c, err := main.OpenWorkflowMedia(ctx, dial, localipc.WorkflowStart, false)
		if err != nil {
			return chainMsg{err: err}
		}
		s := &starMediaStart{client: c, params: params, seed: seed}
		v, err := c.WorkflowPreflight(ctx, chainPreflightParams(params))
		if err == nil && !reflect.DeepEqual(report, v) {
			err = localipc.Error{Code: localipc.CodePermissionEscalation}
		}
		if err == nil {
			s.data, err = seed.read()
		}
		return chainMsg{media: s, err: err}
	})
}

func (s *starMediaStart) uploadParams() (any, string) {
	ws, meta := s.params.Workspace, s.seed.meta
	label := fmt.Sprintf("%s · %s · %d 字节 · SHA-256 %s", graphPortText(s.seed.port), meta.MIME, meta.Bytes, meta.SHA256)
	if s.uploadID != "" {
		label += " · 上传编号 " + s.uploadID
	}
	switch {
	case s.seed.port.Modality == agentprofile.Image:
		return localipc.MediaUploadParams{Workspace: ws, MIME: meta.MIME, Data: s.data}, label
	case s.uploadID == "":
		return localipc.MediaUploadBeginParams{Workspace: ws, MIME: meta.MIME, Bytes: meta.Bytes, SHA256: meta.SHA256}, label
	case s.offset < len(s.data):
		end := min(s.offset+localipc.MaxMediaUploadChunkBytes, len(s.data))
		return localipc.MediaUploadChunkParams{Workspace: ws, UploadID: s.uploadID, Offset: s.offset, Data: s.data[s.offset:end]},
			fmt.Sprintf("分片 %d–%d / %d · %s", s.offset+1, end, len(s.data), label)
	default:
		return localipc.MediaUploadCommitParams{Workspace: ws, UploadID: s.uploadID}, label
	}
}

func (p *starChain) nextMedia(m *coreModel, s *starMediaStart) tea.Cmd {
	fail := func(reason string) tea.Cmd {
		_ = s.client.Close()
		if s.launch != nil {
			p.forget(s.launch)
		}
		p.show("prepare")
		p.invalidate()
		p.note = reason + " · 未启动，按 R 重检"
		return nil
	}
	if !m.canDialStarMedia() || s.client.Disconnected() || p.dir.check() != nil || s.seed != p.draft.seed ||
		!reflect.DeepEqual(s.params, p.startParams()) || !reflect.DeepEqual(s.params, p.reviewed) || p.mediaIssue(m) != "" {
		return fail("媒体、授权或目标已变")
	}
	if s.seed.path == "" || s.mediaID != "" {
		params := s.params
		if s.mediaID != "" {
			params.SeedAttachment = &localipc.SeedAttachment{PortID: s.seed.port.PortID, MediaID: s.mediaID}
		}
		attempt, err := s.client.PrepareWorkflowStart(params)
		if err != nil {
			return fail(chainError(err))
		}
		l := s.launch
		if l == nil {
			l = p.reserveLaunch(true)
		}
		l.attempt = attempt
		l.write = &chainWrite{launch: l}
		if s.mediaID != "" {
			l.write.step = "种子 " + graphPortText(s.seed.port) + " · 媒体编号 " + s.mediaID
		}
		return p.submitLaunch(m, l, s.client)
	}
	params, label := s.uploadParams()
	a, err := s.client.PrepareWorkflowMedia(params, s.seed.meta)
	if err != nil {
		return fail(chainError(err))
	}
	if s.launch == nil {
		s.launch = p.reserveLaunch(true)
	}
	w := &chainWrite{launch: s.launch, media: a, step: label}
	s.launch.write = w
	return p.run(m, "上传种子 · "+label, w, false, func(ctx context.Context, _ *coreclient.Client) chainMsg {
		id, err := a.WriteOnce(ctx)
		if err == nil {
			switch step := params.(type) {
			case localipc.MediaUploadBeginParams:
				s.uploadID = id
			case localipc.MediaUploadChunkParams:
				s.offset += len(step.Data)
			default:
				s.mediaID = id
			}
		}
		return chainMsg{media: s, err: err}
	})
}

func (w *chainWrite) checkMedia(ctx context.Context, main *coreclient.Client, dial coreclient.Redial) chainMsg {
	if w.media == nil && main.Negotiated().Supports(localipc.GroupProfiles) != w.launch.profiles {
		// A receipt check must not silently change the launch candidate grants.
		return chainMsg{err: localipc.Error{Code: localipc.CodeRunUnresolved}}
	}
	c, err := main.OpenWorkflowMedia(ctx, dial, w.key().Method, true)
	if err != nil {
		return chainMsg{err: localipc.Error{Code: localipc.CodeRunUnresolved}}
	}
	defer c.Close()
	if w.media != nil {
		return chainMsg{err: c.CheckWorkflowMedia(ctx, w.media)}
	}
	v, err := c.CheckWorkflowStart(ctx, w.launch.attempt)
	return chainMsg{started: v, err: err}
}
