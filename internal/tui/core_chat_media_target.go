package tui

import (
	"cmp"
	"context"
	"encoding/base64"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const chatMediaTextOnly = "交接或替换后端只传文字，请先在 F1 媒体移除附件并关闭媒体选项"

// Check before the normal composer branches to a template, handoff or
// replacement preview. None of those paths owns an ordinary media draft.
func (m *coreModel) chatMediaTurnProblem(s coreTurnSelection) string {
	d := m.chatMediaDraft()
	if d == nil {
		return ""
	}
	switch {
	case !m.canDialChatMedia():
		return m.ui().text(chatMediaUnavailable, "Media requires persistent Core and a separate media connection to the same instance.")
	case s.profile != nil || m.draftKey == "" && m.starStartPending():
		return m.ui().text("恒星首轮使用独立确认，请先清除恒星或普通媒体草稿", "Star first turns have a separate confirmation. Clear the Star or the media draft.")
	case s.role != nil && m.root.TreeID != "" && *s.role != m.binding.selection.Role:
		return m.ui().text("续聊不能更换原职责", "Cannot change roles on a follow-up.")
	case s.needsHandoff(m.binding.selection):
		return m.ui().mediaTextOnly()
	case m.root.TreeID != "":
		if !m.handoffBoundary() || m.binding.handoffState == localipc.HandoffPending || m.binding.handoffState == localipc.HandoffUnconfirmed ||
			m.root.HandoffState != m.binding.handoffState || m.root.Selection != m.binding.selection ||
			m.pendingHandoffs[m.draftKey] != nil || m.treeSync.needed || m.treeSync.selection || m.treeSync.ahead != nil {
			return m.ui().text("请打开已核实绑定的最新普通轮次，待交接或同步完成后再发送媒体", "Open the latest chat turn with a verified binding. Wait for handoff or sync.")
		}
		src := m.binding.selection
		if v := m.continuity[coreModelRow{driverID: src.Driver, ref: src.Model}]; v != nil && v.Resume.State == "blocked" {
			return m.ui().mediaTextOnly()
		}
		if (d.video || d.skip) && src.Driver != driver.NativeID {
			return m.ui().text("仅 Native 续聊支持选择历史媒体回放范围", "Only Native follow-ups let you choose history media.")
		}
	case d.video || d.skip:
		return m.ui().text("新会话没有历史媒体", "No media history in a new session.")
	}
	for _, f := range d.files {
		if f.invalid || f.instance != m.client.Negotiated().InstanceID {
			return m.ui().text("附件已失效或 Core 实例已换，F1 媒体移除后重选", "Attachment expired or Core changed. Remove and reselect in F1 → Media.")
		}
	}
	return ""
}

// RootView is scoped to the project and always reports the effective latest
// binding, independently of a pinned or paged historical view.
type chatMediaRoot struct {
	scope     agentScope
	run       string
	head      int64
	selection localipc.HandoffSelection
	handoff   string
}

func (p *chatMediaPanel) root() chatMediaRoot {
	return chatMediaRoot{p.scope, p.binding.runID, p.head, p.binding.selection, p.binding.handoffState}
}

func (r chatMediaRoot) check(ctx context.Context, c *coreclient.Client) error {
	if r.scope.tree == "" {
		return nil
	}
	v, err := c.RootView(ctx, localipc.RootViewParams{Workspace: r.scope.workspace, TreeID: r.scope.tree})
	if err != nil {
		return err
	}
	got := v.RootView
	if got.TreeID != r.scope.tree || got.TreeKind != localipc.TreeKindAgent || got.RunID != r.run ||
		got.HeadSeq != r.head || got.Selection != r.selection || got.HandoffState != r.handoff ||
		got.ArchivedAt != "" || !driver.TaskTerminal(got.State).Valid() {
		return localipc.Error{Code: localipc.CodeHeadConflict}
	}
	return nil
}

type chatMediaTarget struct {
	driver, model, revision, drawing string
	images, bytes, requestBytes      int
	video, self                      bool
}

// The catalog doesn't expose per-model media declarations. Use config_get's
// public projection and bind all reads to the same saved revision.
func readChatMediaTarget(ctx context.Context, c *coreclient.Client, params localipc.StartTurnParams, root chatMediaRoot, draw bool) (chatMediaTarget, error) {
	var t chatMediaTarget
	conflict := localipc.Error{Code: localipc.CodeConfigConflict}
	read := func(id, key string) (localipc.ConfigView, error) {
		v, err := c.ConfigGet(ctx, localipc.ConfigGetParams{ProviderID: id, ModelKey: key})
		if err != nil {
			return localipc.ConfigView{}, err
		}
		cfg := v.Config
		if cfg.State != "editable" || cfg.SavedRevision == "" || t.revision != "" && t.revision != cfg.SavedRevision ||
			id != "" && (cfg.Provider == nil || cfg.Provider.ID != id || !cfg.Provider.Enabled) {
			return localipc.ConfigView{}, conflict
		}
		t.revision = cfg.SavedRevision
		return cfg, nil
	}
	model := func(ref string) (localipc.ConfigView, error) {
		id, key, ok := driver.SplitModelRef(ref)
		if !ok || starUnsafe(ref, false) || starSensitive(ref) {
			return localipc.ConfigView{}, conflict
		}
		cfg, err := read(id, key)
		if err == nil && cfg.Provider.Driver == "" && cfg.Model == nil {
			cfg, err = read(id, ref)
		}
		if err == nil && cfg.Failure != nil {
			return localipc.ConfigView{}, localipc.Error{Code: localipc.CodeCredentialUnavailable}
		}
		return cfg, err
	}
	t.model = root.selection.Model
	if params.Model != nil {
		t.model = *params.Model
	} else if t.model == "" {
		v, err := read("", "")
		if err != nil {
			return t, err
		}
		t.model = v.Main
	}
	cfg, err := model(t.model)
	if err != nil {
		return t, err
	}
	t.driver = cmp.Or(cfg.Provider.Driver, driver.NativeID)
	if params.Driver != nil && t.driver != *params.Driver || params.Provider != nil && *params.Provider != cfg.Provider.ID ||
		root.scope.tree != "" && (t.driver != root.selection.Driver || cfg.Provider.ID != root.selection.Provider ||
			t.driver != driver.NativeID && t.model != root.selection.Model) {
		return t, localipc.Error{Code: localipc.CodeBindingMismatch}
	}
	switch t.driver {
	case driver.NativeID:
		if cfg.Model != nil {
			protocol := connectSavedProtocol(cfg.Provider)
			if cfg.Model.ImageInput {
				t.images = providerapi.MaxImagesPerTurn
				t.bytes, t.requestBytes = providerconfig.ProtocolImageLimits(protocol)
			}
			t.video = cfg.Model.VideoInput && protocol == providerconfig.ProtocolGeminiGenerate
			t.self = cfg.Model.ImageOutput && protocol == providerconfig.ProtocolOpenAIResponses
		}
	case providerconfig.CodexDriver:
		t.images, t.bytes = 16, providerapi.MaxInputImageBytes
	case providerconfig.ClaudeDriver:
		t.images, t.bytes, t.requestBytes = 16, 5<<20, 20<<20
	case providerconfig.ACPDriver:
		// Only the actual ACP session can establish image support. Never
		// launch a capability probe or infer it from another connection.
		t.images, t.bytes = 1, 5<<20
	default:
		return t, localipc.Error{Code: localipc.CodeModalityUnsupported}
	}
	// config_get names the recipient for a new session only. Continuations
	// retain the initial ceiling and recipient in Core's private binding.
	if t.driver != providerconfig.ACPDriver && root.scope.tree == "" {
		t.drawing = cfg.Models[providerconfig.RoleImage]
		if t.drawing == "" && t.self {
			t.drawing = t.model
		}
		if starUnsafe(t.drawing, false) || starSensitive(t.drawing) {
			return t, conflict
		}
		if draw && t.drawing != "" && t.drawing != t.model {
			receiver, err := model(t.drawing)
			if err != nil {
				return t, err
			}
			if receiver.Provider.Driver != "" || receiver.Model == nil || !receiver.Model.ImageOutput ||
				connectSavedProtocol(receiver.Provider) != providerconfig.ProtocolOpenAIResponses {
				return t, localipc.Error{Code: localipc.CodeModalityUnsupported}
			}
		}
	}
	return t, root.check(ctx, c)
}

func (t chatMediaTarget) problem(d *chatMediaDraft, tree string, l uiLanguage) string {
	if d.draw && (t.driver == providerconfig.ACPDriver || tree == "" && t.drawing == "") {
		return l.text("当前目标没有可用的绘图声明。请选择支持图片输出的 Responses 模型或设置绘图模型", "Choose a Responses model with image output or configure a drawing model.")
	}
	if d.video && (!t.video || d.skip || d.draw) {
		return l.text("历史视频需要开启 videoInput 的 Native Gemini，不能同时绘图或跳过旧媒体", "Video history requires Native Gemini with videoInput. Disable drawing and skipping old media.")
	}
	if len(d.files) == 0 {
		return ""
	}
	if d.files[0].video() {
		if !t.video || len(d.files) != 1 || d.draw {
			return l.text("只能附一个视频，需开启 videoInput 的 Native Gemini，视频轮不能绘图", "One video only. Requires Native Gemini with videoInput and no drawing.")
		}
		return ""
	}
	if d.video || t.images == 0 || len(d.files) > t.images {
		return l.text("请检查图片输入、数量及媒体类型。ACP 未核实能力时限一张图片", "Check image input, count and type. Unverified ACP supports at most one image.")
	}
	total := 0
	for _, f := range d.files {
		if f.video() || f.meta.Bytes > t.bytes || !strings.HasPrefix(f.meta.MIME, "image/") {
			return l.text("附件类型或大小超出目标模型限制", "Attachment type or size exceeds the target model’s limits.")
		}
		total += base64.StdEncoding.EncodedLen(f.meta.Bytes)
	}
	if t.requestBytes > 0 && total > t.requestBytes {
		return l.text("图片合计超过目标请求大小上限，请减少附件", "Images exceed the request size limit. Remove some files.")
	}
	return ""
}
