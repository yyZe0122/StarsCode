package tui

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (l uiLanguage) connectGetModel(ctx context.Context, c *coreclient.Client, id, key, revision string) (localipc.ConfigView, string) {
	r, err := c.ConfigGet(ctx, localipc.ConfigGetParams{ProviderID: id, ModelKey: key})
	if err != nil {
		return localipc.ConfigView{}, l.connectError(err)
	}
	v := r.Config
	if v.State != "editable" || v.SavedRevision != revision || v.Provider == nil || v.Provider.ID != id || v.Provider.Options == nil {
		return localipc.ConfigView{}, l.text("模型或修订已变化，请重新打开", "Model or revision changed. Reopen the panel.")
	}
	return v, ""
}

// The catalog is a union of bindings and declarations. Only an ambiguous
// bound short name needs an additional exact lookup.
func (l uiLanguage) connectModelAliases(ctx context.Context, c *coreclient.Client, v localipc.ConfigView, items []localipc.CatalogItem) (map[string]string, string) {
	id := v.Provider.ID
	aliases := map[string]string{}
	listed := map[string]bool{}
	for _, item := range items {
		if item.ProviderID == id && !item.Manual && item.Model != "" {
			listed[item.Model] = true
		}
	}
	bindings := []string{v.Main}
	for _, ref := range v.Models {
		bindings = append(bindings, ref)
	}
	slices.Sort(bindings)
	for _, ref := range slices.Compact(bindings) {
		key := strings.TrimPrefix(ref, id+"/")
		if !listed[ref] || !listed[id+"/"+ref] {
			continue
		}
		exact, problem := l.connectGetModel(ctx, c, id, key, v.SavedRevision)
		if problem != "" {
			return nil, problem
		}
		if exact.Model == nil {
			aliases[key] = ref
		}
	}
	return aliases, ""
}

type connectModelEdit struct {
	key   string
	saved bool
	value providerconfig.Model
	limit providerconfig.ModelLimit
	patch providerconfig.Fields
}

func (p *connectPanel) readModel(ctx context.Context, key string) tea.Cmd {
	tr := p.lang.text
	f := &p.form
	if !f.native() || f.original == nil || !driver.SelectionValue(key) {
		p.note = tr("请先选中已保存实例中的直连模型", "Select a direct API model from a saved instance first.")
		return nil
	}
	if f.endpointChanged() || f.auth != "keep" || len(f.headers.patch) != 0 || p.password.text != "" {
		p.note = tr("请先保存连接和认证修改，再编辑模型", "Save connection and authentication changes before editing the model.")
		return nil
	}
	if real := f.aliases[key]; real != "" {
		key = real
	}
	// A manual candidate must not shadow an existing prefixed declaration.
	if !slices.ContainsFunc(p.items, func(item localipc.CatalogItem) bool { return item.Model == f.id+"/"+key }) && slices.Contains(f.selected, f.id+"/"+key) {
		p.note = tr("已有带前缀的模型键，请直接编辑原条目", "A prefixed model key already exists. Edit the original entry.")
		return nil
	}
	c, id, revision, lang := p.client, f.id, p.view.SavedRevision, p.lang
	return p.start(ctx, "读取模型", func(ctx context.Context) coreConnectMsg {
		v, problem := lang.connectGetModel(ctx, c, id, key, revision)
		return coreConnectMsg{view: v, problem: problem, modelKey: key}
	})
}

func (p *connectPanel) openModelEdit(key string, v localipc.ConfigView) {
	p.model = connectModelEdit{key: key, saved: v.Model != nil, patch: providerconfig.Fields{}}
	if v.Model != nil {
		p.model.value = *v.Model
		if v.Model.Limit != nil {
			p.model.limit = *v.Model.Limit
		}
	}
	if level, ok := p.form.efforts[key]; ok {
		p.model.value.ReasoningEffort = level
		p.model.patch["reasoningEffort"] = level
	}
	p.sectionFocus, p.focus, p.page = p.focus, 0, "advanced"
}

var connectFormats = []string{"", "auto", "json_object", "json_schema"}

func (d *connectModelEdit) options(l uiLanguage) []connectOption {
	tr := l.text
	v := d.value
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	temp := ""
	if v.Temperature != nil {
		temp = strconv.FormatFloat(*v.Temperature, 'g', -1, 64)
	}
	rows := []connectOption{
		{"name", v.Name, tr("显示别名 · ", "Display alias · ") + v.Name, tr("不更改模型键或用途绑定。", "Keeps model key and assignments unchanged.")},
		{"wireID", v.ID, tr("实际 API 模型 ID · ", "Actual API model ID · ") + v.ID, tr("留空时使用模型引用中的名称。修改可能暂停旧会话续聊。", "Blank uses the name in the reference. Changes may prevent resuming existing sessions.")},
		{"contextWindow", number(v.ContextWindow), tr("上下文窗口 · ", "Context window · ") + number(v.ContextWindow), tr("Token 数。0 表示采用别名或自动值。", "In tokens. 0 uses the alias or automatic value.")},
		{"maxTokens", number(v.MaxTokens), tr("单次最大输出 · ", "Max output per call · ") + number(v.MaxTokens), tr("单位为 Token，须小于窗口。0 表示采用别名或自动值。", "Tokens, below the window size. 0 uses the alias or automatic value.")},
		{"context", number(d.limit.Context), "limit.context · " + number(d.limit.Context), tr("窗口别名。仅当窗口为 0 时生效。", "Window alias. Applies only when the context window is 0.")},
		{"output", number(d.limit.Output), "limit.output · " + number(d.limit.Output), tr("输出别名。仅当最大输出为 0 时生效。", "Output alias. Applies only when max output is 0.")},
		{"temperature", temp, tr("温度 · ", "Temperature · ") + temp, tr("填 0 至 2，已有值不能清空。", "Enter 0 to 2. An existing value cannot be cleared.")},
		{"modelFormat", "", tr("响应格式 · ", "Response format · ") + v.ResponseFormat, tr("仅 Chat 支持，空值继承实例设置。", "Chat only. Leave blank to inherit from the instance.")},
		{"reasoningEffort", v.ReasoningEffort, tr("推理强度 · ", "Reasoning effort · ") + v.ReasoningEffort, tr("仅 Chat / Responses，空值恢复默认。", "Chat or Responses only. Blank restores the default.")},
		{"nativeCompaction", "", tr("原生压缩 · ", "Native compaction · ") + l.connectOn(v.NativeCompaction), tr("仅 Responses，须确认服务支持原生压缩。", "Responses only. Check native compaction support first.")},
		{"imageInput", "", tr("图片输入 · ", "Image input · ") + l.connectOn(v.ImageInput), tr("允许将图片发送给支持识图的服务。", "Allow sending images to a vision-capable service.")},
		{"imageOutput", "", tr("图片输出 · ", "Image output · ") + l.connectOn(v.ImageOutput), tr("仅 Responses，实际绘图可能产生费用。", "Responses only. Generating images may incur charges.")},
		{"videoInput", "", tr("短视频输入 · ", "Short video input · ") + l.connectOn(v.VideoInput), tr("仅 Gemini，须确认服务支持视频。", "Gemini only. Check video support first.")},
		{"saveModel", "", tr("复核并保存模型 ›", "Review and save model ›"), tr("仅保存本条模型。若首次建表，会同时保留已绑定的透传模型。", "Save this model only. Creating the first list also keeps assigned pass-through models.")},
	}
	if d.saved {
		rows = append(rows, connectOption{"removeModel", "", tr("删除模型…", "Delete model…"), tr("进入删除与改绑页。", "Review deletion and reassignment.")})
	}
	return rows
}

func (d *connectModelEdit) toggle(action string, back bool) {
	v := &d.value
	var flag *bool
	switch action {
	case "nativeCompaction":
		flag = &v.NativeCompaction
	case "imageInput":
		flag = &v.ImageInput
	case "imageOutput":
		flag = &v.ImageOutput
	case "videoInput":
		flag = &v.VideoInput
	case "modelFormat":
		v.ResponseFormat = connectCycle(connectFormats, v.ResponseFormat, back)
		d.patch["responseFormat"] = v.ResponseFormat
		return
	default:
		return
	}
	*flag = !*flag
	d.patch[action] = *flag
}

func (d *connectModelEdit) accept(field, value string, l uiLanguage) string {
	tr := l.text
	v := &d.value
	switch field {
	case "name":
		v.Name, d.patch[field] = value, value
	case "wireID":
		if value != "" && !driver.SelectionValue(value) {
			return tr("请输入准确的 API 模型 ID 或清空", "Enter the exact API model ID or clear the field.")
		}
		v.ID, d.patch["id"] = value, value
	case "reasoningEffort":
		if value != "" && !providerconfig.ValidEffortToken(value) {
			return tr("请填写有效强度标识或清空", "Enter a valid effort ID or clear the field.")
		}
		v.ReasoningEffort, d.patch[field] = value, value
	case "temperature":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || n < 0 || n > 2 {
			return tr("温度须为 0 至 2 的数值", "Temperature must be a number from 0 to 2.")
		}
		v.Temperature, d.patch[field] = &n, n
	case "contextWindow", "maxTokens", "context", "output":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 {
			return tr("请输入非负整数，0 表示自动", "Enter a nonnegative integer. 0 means automatic.")
		}
		switch field {
		case "contextWindow":
			v.ContextWindow, d.patch[field] = n, n
		case "maxTokens":
			v.MaxTokens, d.patch[field] = n, n
		default:
			if field == "context" {
				d.limit.Context = n
			} else {
				d.limit.Output = n
			}
			patch, ok := d.patch["limit"].(providerconfig.Fields)
			if !ok {
				patch = providerconfig.Fields{}
				d.patch["limit"] = patch
			}
			patch[field] = n
		}
	}
	return ""
}

func (p *connectPanel) reviewModel() {
	tr := p.lang.text
	d, f := &p.model, &p.form
	v := d.value
	if d.saved && len(d.patch) == 0 {
		p.note = tr("没有待保存的模型修改", "No model changes to save.")
		return
	}
	if (v.ImageOutput || v.NativeCompaction) && f.protocol != providerconfig.ProtocolOpenAIResponses ||
		v.VideoInput && f.protocol != providerconfig.ProtocolGeminiGenerate || v.ResponseFormat != "" && f.protocol != providerconfig.ProtocolOpenAIChat ||
		v.ReasoningEffort != "" && !f.nativeEffort() {
		p.note = tr("请核对协议，响应格式、媒体、原生压缩或强度不匹配", "Check protocol support for response format, media, native compaction and effort.")
		return
	}
	ops := []providerconfig.Operation{{Op: "put_model", ProviderID: f.id, ModelKey: d.key, Fields: d.patch}}
	details := []string{f.protocol + " · " + f.address, tr("仅修改本机条目，实际 API ID 变更可能暂停旧会话。启用媒体后可向服务发送对应内容，可能产生费用。", "Only the local entry changes. Changing the API ID may pause existing sessions. Enabled media can be sent to the service and may incur charges.")}
	for _, row := range d.options(p.lang) {
		if row.action != "saveModel" && row.action != "removeModel" {
			details = append(details, row.label)
		}
	}
	first := true
	for _, item := range p.items {
		if item.ProviderID != f.id || !item.Manual {
			continue
		}
		if first {
			first = false
			details = append(details, tr("首次建表后仅接受表内模型。", "Once a list exists, only listed models are accepted."))
		}
		key := strings.TrimPrefix(item.Model, f.id+"/")
		if key != "" && key != d.key {
			details = append(details, tr("保留已绑定模型 · ", "Keep assigned model · ")+item.Model)
			ops = append(ops, providerconfig.Operation{Op: "put_model", ProviderID: f.id, ModelKey: key, Fields: providerconfig.Fields{}})
		}
	}
	p.reviewOps("保存 HTTP 模型", f.id+"/"+d.key, ops, details...)
}
