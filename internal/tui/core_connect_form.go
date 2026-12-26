package tui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type connectProduct struct {
	id, name, program string
	suggestions       []string
}

// Local examples mirror the desktop setup picker. They imply no account access.
var connectProducts = []connectProduct{
	{"codex", "Codex", "codex", []string{"gpt-6.2-sol", "gpt-6-luna"}},
	{"claude", "Claude Code", "claude", []string{"sonnet", "opus", "haiku"}},
	{"antigravity", "Antigravity CLI", "agy", []string{"gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-carbon-medium"}},
	{"kimi", "Kimi Code", "", []string{"kimi-code/kimi-for-coding"}},
	{"openai", "OpenAI", "", []string{"gpt-5.5", "gpt-5.4", "gpt-5.4-mini"}},
	{"anthropic", "Anthropic", "", []string{"claude-sonnet-5", "claude-opus-5", "claude-haiku-4-5"}},
	{"gemini", "Google Gemini", "", []string{"gemini-3.5-flash", "gemini-3.5-flash-lite", "gemini-3.1-pro-preview"}},
	{"deepseek", "DeepSeek", "", []string{"deepseek-v4-flash", "deepseek-v4-pro"}},
	{"custom", "自定义 HTTP(S)", "", nil},
}

// Local commands have a different trust and permission model from Kimi.
var connectACP = connectProduct{"acp", "通用 ACP", "", []string{"@default"}}

var connectProtocols = []string{
	providerconfig.ProtocolOpenAIResponses, providerconfig.ProtocolOpenAIChat,
	providerconfig.ProtocolAnthropicMessages, providerconfig.ProtocolGeminiGenerate,
}

func (p connectProduct) label(lang uiLanguage) string {
	switch p.id {
	case "custom":
		return lang.text(p.name, "Custom HTTP(S)")
	case "acp":
		return lang.text(p.name, "Generic ACP")
	}
	return p.name
}

func (p connectProduct) driverID() string {
	if p.id == "kimi" || p.id == "acp" {
		return providerconfig.ACPDriver
	}
	if p.program != "" {
		return p.id
	}
	return driver.NativeID
}

type connectForm struct {
	lang                           uiLanguage
	product                        connectProduct
	original                       *providerconfig.ProviderView
	id, program, login, permission string
	protocol, address, auth, env   string
	selected                       []string
	use                            string
	bind                           bool
	levels                         map[string][]string
	efforts                        map[string]string
	manual                         []string
	remote                         []string
	programs                       []localipc.OfficialProgram
	display                        string
	enabled, usage                 bool
	path, format, version          string
	headers                        connectRefs
	aliases                        map[string]string
	args, modes                    []string
	hiddenArgs                     bool
	mode                           string
	observedModel                  string
	observedLevels                 []string
	trusted                        bool
}

func (f *connectForm) native() bool { return f.product.driverID() == driver.NativeID }
func (f *connectForm) acp() bool    { return f.product.id == "acp" }

func (f *connectForm) commandChanged() bool {
	return f.original == nil || f.program != f.original.Executable || f.hiddenArgs && f.args != nil || !slices.Equal(f.args, f.original.ACPArgs)
}

// As with MCP, nil keeps a hidden argument list and [] explicitly clears it.
func (f *connectForm) keepsPrivateArgs() bool {
	return f.hiddenArgs && f.args == nil
}

func (f *connectForm) commandText() string {
	if f.keepsPrivateArgs() {
		return f.program + f.lang.text(" · •••• 保留已存参数，替换或清空并保存后才能检查", " · •••• Saved arguments kept. Replace or clear and save before checking.")
	}
	return connectList(append([]string{f.program}, f.args...))
}

func (f *connectForm) preset() string {
	if f.product.id == "openai" {
		return f.protocol
	}
	return f.product.id
}

func (f *connectForm) suggestions() []string {
	if f.product.id == "openai" && f.protocol == providerconfig.ProtocolOpenAIChat {
		return []string{"gpt-5.4", "gpt-5.4-mini", "gpt-4.1"}
	}
	return f.product.suggestions
}

func newConnectForm(product connectProduct, items []localipc.CatalogItem) connectForm {
	f := connectForm{product: product, id: product.id, program: product.program, login: "local", permission: "full", enabled: true, usage: true,
		levels: map[string][]string{}, efforts: map[string]string{}}
	used := make(map[string]bool)
	for _, item := range items {
		used[item.ProviderID] = true
	}
	for n := 2; used[f.id]; n++ {
		f.id = fmt.Sprintf("%s-%d", product.id, n)
	}
	if f.native() {
		f.protocol = providerconfig.ProtocolOpenAIResponses
		f.auth = "secret"
		if preset, ok := providerconfig.ModelListPreset(f.preset()); ok {
			f.protocol, f.address = preset.Protocol, preset.BaseURL
		} else {
			f.protocol, f.auth = providerconfig.ProtocolOpenAIChat, "none"
		}
	} else if f.acp() {
		f.selectModel("@default", true)
	}
	return f
}

func connectLogin(provider *providerconfig.ProviderView) string {
	if provider.AuthMode != "" {
		return provider.AuthMode
	}
	if provider.Driver == providerconfig.AntigravityDriver {
		return "local"
	}
	return "isolated"
}

func connectPermission(provider *providerconfig.ProviderView) string {
	if provider.PermissionMode == "" {
		return "full"
	}
	return provider.PermissionMode
}

func savedConnectForm(v localipc.ConfigView, items []localipc.CatalogItem) (connectForm, string) {
	return uiLanguage(false).savedConnectForm(v, items)
}

func (l uiLanguage) savedConnectForm(v localipc.ConfigView, items []localipc.CatalogItem) (connectForm, string) {
	tr := l.text
	provider := v.Provider
	product := provider.Driver
	switch product {
	case "":
		if provider.Options == nil {
			return connectForm{}, tr("无法读取已保存的 HTTP 实例", "Cannot read the saved HTTP instance.")
		}
		product = "custom"
	case providerconfig.ACPDriver:
		switch provider.ACPProfile {
		case providerconfig.LocalCommandACPProfile:
			if provider.Executable == "" || provider.AuthMode != "local" {
				return connectForm{}, tr("通用 ACP 程序或登录范围不完整", "Generic ACP program or sign-in scope is incomplete.")
			}
		case providerconfig.KimiCodeACPProfile:
			product = "kimi"
		default:
			return connectForm{}, tr("无法识别 ACP 配置", "Unrecognized ACP settings.")
		}
	}
	choice := connectACP
	if product != choice.id {
		idx := slices.IndexFunc(connectProducts, func(p connectProduct) bool { return p.id == product })
		if idx < 0 {
			return connectForm{}, tr("无法识别连接类型", "Unrecognized connection type.")
		}
		choice = connectProducts[idx]
	}
	f := newConnectForm(choice, nil)
	f.lang = l
	f.original, f.id = provider, provider.ID
	f.display, f.enabled, f.usage = provider.DisplayName, provider.Enabled, provider.UsageAccess
	maps.Copy(f.levels, provider.SupportedEfforts)
	if f.native() {
		f.address, f.protocol = provider.Options.BaseURL, connectSavedProtocol(provider)
		f.path, f.format, f.version = provider.Options.CompletionPath, provider.Options.ResponseFormat, provider.Options.AnthropicVersion
		f.headers.saved = provider.Options.Headers
		if provider.Options.URLRedacted {
			f.address, f.path = "", ""
		}
		// A saved endpoint always uses the provider/revision query. An exact
		// preset match supplies only the label and its offline suggestions.
		for _, product := range connectProducts {
			id := product.id
			if id == "openai" {
				id = f.protocol
			}
			if preset, ok := providerconfig.ModelListPreset(id); ok && f.protocol == preset.Protocol && f.address == preset.BaseURL && !provider.Options.URLRedacted {
				f.product = product
				break
			}
		}
		f.auth = "keep"
		for _, item := range items {
			if item.ProviderID == f.id && item.Model != "" {
				f.selected = append(f.selected, strings.TrimPrefix(item.Model, f.id+"/"))
			}
		}
	} else {
		f.login, f.permission, f.program = connectLogin(provider), connectPermission(provider), provider.Executable
		if f.acp() && connectPrivateArgs(provider.ACPArgs) {
			safe := *provider
			safe.ACPArgs = nil
			f.original, f.hiddenArgs = &safe, true
		}
		f.args, f.mode = slices.Clone(f.original.ACPArgs), provider.ACPMode
		f.selected, f.use = slices.Clone(provider.ModelIDs), ""
		if f.acp() && f.selected == nil {
			f.selectModel("@default", true)
		}
		maps.Copy(f.efforts, provider.ModelEfforts)
	}
	if len(f.selected) > 0 {
		f.use = f.selected[0]
		if id, ok := strings.CutPrefix(v.Main, f.id+"/"); ok && slices.Contains(f.selected, id) {
			f.use = id
		}
	}
	return f, ""
}

func (f *connectForm) selectModel(id string, use bool) {
	if !slices.Contains(f.selected, id) {
		f.selected = append(f.selected, id)
	}
	if use || f.use == "" {
		f.use = id
	}
}

func (f *connectForm) toggleModel(id string) {
	i := slices.Index(f.selected, id)
	if i < 0 {
		f.selectModel(id, false)
		return
	}
	f.selected = slices.Delete(f.selected, i, i+1)
	if f.use == id {
		f.use = ""
		if len(f.selected) > 0 {
			f.use = f.selected[0]
		}
	}
}

func (f *connectForm) resetSource() {
	f.remote, f.programs = nil, nil
	f.trusted, f.modes = false, nil
	f.observedModel, f.observedLevels = "", nil
	if f.acp() && f.original != nil {
		f.mode = ""
		if !f.commandChanged() {
			f.mode = f.original.ACPMode
		}
	}
	f.levels = map[string][]string{}
	f.efforts = map[string]string{}
	if p := f.original; p != nil && !f.native() && !f.commandChanged() && f.login == connectLogin(p) {
		maps.Copy(f.levels, p.SupportedEfforts)
		maps.Copy(f.efforts, p.ModelEfforts)
	}
}

func connectSavedProtocol(p *providerconfig.ProviderView) string {
	value := strings.TrimSpace(p.Protocol)
	if value == "" {
		value = strings.TrimSpace(p.Type)
	}
	switch strings.ToLower(value) {
	case "openai", "responses", providerconfig.ProtocolOpenAIResponses:
		return providerconfig.ProtocolOpenAIResponses
	case "anthropic", "anthropic-compatible", "claude", providerconfig.ProtocolAnthropicMessages:
		return providerconfig.ProtocolAnthropicMessages
	case "gemini", "google", "google-generative-ai", providerconfig.ProtocolGeminiGenerate:
		return providerconfig.ProtocolGeminiGenerate
	default:
		return providerconfig.ProtocolOpenAIChat
	}
}

func (f *connectForm) endpointChanged() bool {
	o := f.original.Options
	if o.URLRedacted {
		return f.address != "" || f.path != "" || f.protocol != connectSavedProtocol(f.original)
	}
	return f.address != o.BaseURL || f.path != o.CompletionPath || f.protocol != connectSavedProtocol(f.original)
}

func connectLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	})
}

func connectAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && !strings.ContainsAny(s, "?#\\") && !strings.ContainsFunc(s, unicode.IsSpace) && connectLine(s)
}

var connectEnvName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")
var connectReservedID = regexp.MustCompile("^(con|prn|aux|nul|com[1-9]|lpt[1-9])$")

func connectNewEnv() string {
	var buf [16]byte
	rand.Read(buf[:])
	return "STARSCODE_API_KEY_" + strings.ToUpper(hex.EncodeToString(buf[:]))
}

func (f *connectForm) validateID(id string, items []localipc.CatalogItem) string {
	tr := f.lang.text
	if !driver.SelectionValue(id) || !connectLine(id) || strings.Contains(id, "/") {
		return tr("实例 ID 不能为空，不能含 /、控制字符或首尾空白", "Enter an instance ID without /, control characters or surrounding spaces.")
	}
	if !f.native() && (!driver.ValidMachineID(id) || connectReservedID.MatchString(id)) {
		return tr("官方实例 ID 以小写字母开头，限小写字母、数字、_ 和 -，最多 64 位，避开系统保留名", "Start with a lowercase letter. Use up to 64 lowercase letters, digits, _ or -. Avoid reserved names.")
	}
	if slices.ContainsFunc(items, func(item localipc.CatalogItem) bool { return item.ProviderID == id }) {
		return tr("实例 ID 已存在，请换一个 ID 或从管理入口编辑", "ID in use. Choose another or edit the existing instance under Manage.")
	}
	return ""
}

func (f *connectForm) validProgram(s string) bool {
	return connectLine(s) && (s != "" && s == f.product.program || filepath.IsAbs(s) && !slices.Contains(strings.Split(filepath.ToSlash(s), "/"), ".."))
}
