package tui

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type terminalQuota struct {
	providers []quotaTarget
	report    localipc.OfficialQuotaReport
}

type quotaTarget struct {
	id, product, program, revision, login string
}

func (t quotaTarget) label(lang uiLanguage) string {
	tr := lang.text
	login := tr("本机登录", "Local sign-in")
	if t.login == "isolated" {
		login = tr("实例隔离登录", "Isolated sign-in")
	}
	return t.product + " · " + t.id + " · " + login
}

func (t quotaTarget) allowed(v localipc.ConfigView) bool {
	a := v.Provider
	return v.State == "editable" && v.SavedRevision == t.revision && a != nil && a.Enabled && a.UsageAccess &&
		a.ID == t.id && a.Driver == t.product && a.Executable == t.program && connectLogin(a) == t.login &&
		(t.login == "local" || t.login == "isolated" && t.product == "codex") &&
		localipc.ValidOfficialSetupProduct(a.Driver) && !starSensitive(t.id) && !starSensitive(t.program) && !starUnsafe(t.program, false)
}

// Listing candidates uses saved local configuration only. Never use a probe
// or a quota request to discover whether an installation is available.
func (p *terminalPanel) loadQuotas(m *coreModel) tea.Cmd {
	tr := p.lang.text
	lang := p.lang
	p.quota = terminalQuota{}
	return p.start(m, tr("读取已授权的本机实例", "Loading authorized local instances"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		v, problem := lang.connectRead(ctx, c, "")
		if problem != "" {
			return terminalMsg{problem: problem}
		}
		items, problem := lang.connectCatalog(ctx, c)
		if problem != "" {
			return terminalMsg{problem: problem}
		}
		seen := map[string]bool{}
		var targets []quotaTarget
		for _, item := range items {
			if !item.Enabled || !item.UsageAccess || seen[item.ProviderID] || !localipc.ValidOfficialSetupProduct(item.Driver) {
				continue
			}
			seen[item.ProviderID] = true
			cfg, problem := lang.connectRead(ctx, c, item.ProviderID)
			if problem != "" {
				return terminalMsg{problem: problem}
			}
			if cfg.SavedRevision != v.SavedRevision || cfg.Provider == nil || cfg.Provider.ID != item.ProviderID {
				return terminalMsg{problem: tr("配置已变化，按 R 重新读取", "Configuration changed. R reloads.")}
			}
			t := quotaTarget{item.ProviderID, item.Driver, cfg.Provider.Executable, v.SavedRevision, connectLogin(cfg.Provider)}
			if t.allowed(cfg) {
				targets = append(targets, t)
			}
		}
		after, problem := lang.connectRead(ctx, c, "")
		if problem != "" || after.SavedRevision != v.SavedRevision {
			return terminalMsg{problem: tr("配置已变化，按 R 重新读取", "Configuration changed. R reloads.")}
		}
		return terminalMsg{apply: func(p *terminalPanel, _ *coreModel) tea.Cmd {
			p.quota.providers = targets
			return nil
		}}
	})
}

func (p *terminalPanel) quotaKey(m *coreModel, key string) tea.Cmd {
	tr := p.lang.text
	if key != "enter" || p.focus >= len(p.quota.providers) {
		return nil
	}
	lang := p.lang
	t := p.quota.providers[p.focus]
	body := strings.Join([]string{t.label(lang), tr("程序 ", "Program ") + cmp.Or(t.program, tr("官方默认程序", "Official default")), tr("配置修订 ", "Configuration revision ") + t.revision,
		tr("启动该实例的官方程序，使用上述登录方式联网查询账户配额。可能触发服务商限流。", "Start the official program for this instance and query the account quota online using the sign-in above. Provider rate limits may apply."),
		tr("仅查询本实例一次，不发送对话或项目内容。", "Query this instance once. No conversation or project content will be sent.")}, "\n")
	p.review(tr("手动查询官方配额", "Check official quota manually"), body, func(p *terminalPanel, m *coreModel) tea.Cmd {
		dial := m.cfg.Redial
		p.quota = terminalQuota{}
		p.focus = 0
		return p.start(m, fmt.Sprintf(tr("查询 %s 的官方配额", "Checking official quota for %s"), t.label(lang)), func(ctx context.Context, c *coreclient.Client) terminalMsg {
			check, err := c.OpenInspection(ctx, dial)
			if err != nil {
				return terminalMsg{problem: lang.connectError(err)}
			}
			defer check.Close()
			ack := check.Negotiated()
			changed := terminalMsg{problem: tr("实例、修订或用量授权变化，已清空读数。按 R 重新核对", "Instance, revision or usage access changed. Readings cleared. R rechecks.")}
			if !ack.Allows(localipc.OfficialQuotaRead) || !ack.Allows(localipc.ConfigGet) {
				return changed
			}
			cfg, problem := lang.connectRead(ctx, check, t.id)
			if problem != "" || !t.allowed(cfg) || c.Disconnected() || ctx.Err() != nil {
				return changed
			}
			r, err := check.OfficialQuotaRead(ctx, localipc.OfficialQuotaReadParams{ProviderID: t.id, ExpectedRevision: t.revision, Refresh: true})
			if err != nil {
				switch coreErrorCode(err) {
				case "config_conflict", "forbidden", "unknown_provider", "unsupported_command":
					return changed
				case "auth_required", "rate_limited", "inspection_busy":
					return terminalMsg{problem: lang.connectError(err)}
				default:
					return terminalMsg{problem: tr("配额查询失败，未自动重试。请核对官方程序、登录与连接", "Quota check failed. No automatic retry. Check program, sign-in and connection.")}
				}
			}
			report := r.OfficialQuotaRead
			cfg, problem = lang.connectRead(ctx, check, t.id)
			if problem != "" || !t.allowed(cfg) || report.ProviderID != t.id || report.Product != t.product || report.SavedRevision != t.revision || !report.Valid() {
				return changed
			}
			return terminalMsg{apply: func(p *terminalPanel, _ *coreModel) tea.Cmd {
				p.quota.report = report
				return nil
			}}
		})
	})
	return nil
}

func (p *terminalPanel) quotaScreen() terminalScreen {
	tr := p.lang.text
	s := terminalScreen{title: tr("官方配额", "Official quota"), scope: tr("仅列已启用用量访问的官方实例", "Official instances with usage access only"), hints: tr("Enter 核对后查询  R 重读本机配置", "Enter review query  R reload local settings"),
		empty: tr("没有符合条件的 Codex 或 Antigravity 实例", "No eligible Codex or Antigravity instances")}
	for _, t := range p.quota.providers {
		s.rows = append(s.rows, inspectItem{label: t.label(p.lang)})
	}
	r := p.quota.report
	if r.ProviderID == "" {
		return s
	}
	s.scope, s.hints = r.Product+" · "+r.ProviderID, tr("↑↓ 滚动  R 返回本机实例列表", "↑↓ scroll  R local instances")
	lines := []string{tr("采样 ", "Checked at ") + r.CheckedAt, tr("账户配额与本轮用量分别计量", "Account quota and turn usage are measured separately.")}
	now := time.Now()
	for _, g := range r.Groups {
		for _, b := range g.Buckets {
			reset := cmp.Or(b.ResetTime, b.ResetsAt)
			remaining, when := tr("未知", "Unknown"), tr("未知", "Unknown")
			if b.RemainingPercent != nil {
				remaining = strconv.FormatFloat(*b.RemainingPercent, 'f', -1, 64) + "%"
			}
			if reset != nil {
				when = *reset
				if at, err := time.Parse(time.RFC3339Nano, when); err != nil || !at.After(now) {
					remaining = tr("未知（已过重置时间）", "Unknown (reset time passed)")
				}
			}
			window := b.Window
			if b.WindowDurationMins > 0 {
				window += fmt.Sprintf(tr(" · %d 分钟", " · %d min"), b.WindowDurationMins)
			}
			lines = append(lines, fmt.Sprintf("%s · %s · %s", g.GroupName, b.Label, window), tr("剩余 ", "Remaining ")+remaining+tr(" · 重置 ", " · Resets ")+when)
		}
	}
	if len(lines) == 2 {
		lines = append(lines, tr("官方未提供可读配额窗口", "The program reported no readable quota windows."))
	}
	s.body = strings.Join(lines, "\n")
	return s
}
