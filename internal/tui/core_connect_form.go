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

var connectProtocols = []string{
	providerconfig.ProtocolOpenAIResponses, providerconfig.ProtocolOpenAIChat,
	providerconfig.ProtocolAnthropicMessages, providerconfig.ProtocolGeminiGenerate,
}

func (p connectProduct) driverID() string {
	if p.id == "kimi" {
		return providerconfig.ACPDriver
	}
	if p.program != "" {
		return p.id
	}
	return driver.NativeID
}

type connectForm struct {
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
}

func (f *connectForm) native() bool { return f.product.driverID() == driver.NativeID }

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
	f := connectForm{product: product, id: product.id, program: product.program, login: "local", permission: "full",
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
	provider := v.Provider
	product := provider.Driver
	switch product {
	case "":
		if provider.Options == nil {
			return connectForm{}, "无法读取已保存的 HTTP 实例"
		}
		product = "custom"
	case providerconfig.ACPDriver:
		if provider.ACPProfile != providerconfig.KimiCodeACPProfile {
			return connectForm{}, "通用 ACP 请在桌面端管理，仍可从模型选择器选用"
		}
		product = "kimi"
	}
	idx := slices.IndexFunc(connectProducts, func(p connectProduct) bool { return p.id == product })
	if idx < 0 || !provider.Enabled {
		return connectForm{}, "实例已停用或不支持编辑，请在桌面端核对"
	}
	f := newConnectForm(connectProducts[idx], nil)
	f.original, f.id = provider, provider.ID
	maps.Copy(f.levels, provider.SupportedEfforts)
	if f.native() {
		f.address, f.protocol = provider.Options.BaseURL, provider.Protocol
		if provider.Options.URLRedacted {
			f.address = "（地址已脱敏）"
		} else if !connectAddress(f.address) {
			return connectForm{}, "无法核对 HTTP 地址，请先在桌面端检查"
		}
		if f.protocol == "" {
			f.protocol = provider.Type
		}
		if f.protocol == "" {
			f.protocol = providerconfig.ProtocolOpenAIChat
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
		f.selected = slices.Clone(provider.ModelIDs)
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
	f.levels = map[string][]string{}
	f.efforts = map[string]string{}
	if p := f.original; p != nil && !f.native() && f.program == p.Executable && f.login == connectLogin(p) {
		maps.Copy(f.levels, p.SupportedEfforts)
		maps.Copy(f.efforts, p.ModelEfforts)
	}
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
	if !driver.SelectionValue(id) || !connectLine(id) || strings.Contains(id, "/") {
		return "实例 ID 不能为空，不能含 /、控制字符或首尾空白"
	}
	if !f.native() && (!driver.ValidMachineID(id) || connectReservedID.MatchString(id)) {
		return "官方实例 ID 以小写字母开头，限小写字母、数字、_ 和 -，最多 64 位，避开系统保留名"
	}
	if slices.ContainsFunc(items, func(item localipc.CatalogItem) bool { return item.ProviderID == id }) {
		return "实例 ID 已存在，请换一个 ID 或从管理入口编辑"
	}
	return ""
}

func (f *connectForm) validProgram(s string) bool {
	return connectLine(s) && (s != "" && s == f.product.program || filepath.IsAbs(s) && !slices.Contains(strings.Split(filepath.ToSlash(s), "/"), ".."))
}
