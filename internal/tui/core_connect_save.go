package tui

import (
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// No server detail, diagnostic, request body or transport error crosses into
// the panel. Even unrecognized error codes can contain user input.
func (l uiLanguage) connectError(err error) string {
	tr := l.text
	problem, _ := errors.AsType[localipc.Error](err)
	switch problem.Code {
	case "config_exists", "config_conflict":
		return tr("配置版本冲突，请重新打开核对，未覆盖或重试", "Configuration conflict. Reopen to review. No overwrite or retry.")
	case "config_invalid", "config_error":
		return tr("配置无效，请核对实例、程序路径、模型与绑定", "Invalid configuration. Check instance, program path, models and bindings.")
	case "config_in_use":
		return tr("配置仍在使用，请检查模型绑定或正在进行的更新", "Configuration in use. Check model bindings and pending updates.")
	case "credential_in_use":
		return tr("环境变量被共用，请使用独立变量", "Environment variable is shared. Use a dedicated one.")
	case "credential_invalid", "credential_unavailable":
		return tr("凭据不可用，请核对引用与本地值", "Credential unavailable. Check its reference and local value.")
	case "unsupported_command", "forbidden", "instance_changed":
		return tr("连接或授权已变更，请重新打开", "Connection or permissions changed. Reopen the panel.")
	case "auth_required":
		return tr("需要登录，请在官方程序中完成", "Sign in using the official program.")
	case "config_unsafe", "config_io_error":
		return tr("无法安全访问配置，请检查文件及权限", "Cannot safely access configuration. Check file and permissions.")
	case "inspection_busy", "rate_limited":
		return tr("查询繁忙或受限，请稍后再试", "Busy or rate limited. Try again later.")
	case "remote_unavailable", "redirect_blocked", "response_invalid", "response_too_large":
		return tr("模型列表请求失败，仍可手填", "Model list request failed. Enter IDs manually.")
	}
	return tr("操作未完成，请检查 Core 连接和授权", "Operation incomplete. Check Core connection and permissions.")
}

// The catalog cursor is bound to its revision. Read config_get after the
// final page, since the first page itself carries no revision.
func connectCatalog(ctx context.Context, c *coreclient.Client) ([]localipc.CatalogItem, string) {
	return uiLanguage(false).connectCatalog(ctx, c)
}

func (l uiLanguage) connectCatalog(ctx context.Context, c *coreclient.Client) ([]localipc.CatalogItem, string) {
	tr := l.text
	params := localipc.ConfigCatalogParams{View: "saved"}
	var items []localipc.CatalogItem
	seen := map[string]bool{}
	for {
		result, err := c.ConfigCatalog(ctx, params)
		if err != nil {
			return nil, l.connectError(err)
		}
		page := result.Catalog
		if page.View != "saved" || page.Basis != "saved" || seen[page.NextCursor] || page.NextCursor != "" && len(page.Items) == 0 {
			return nil, tr("无法核对已保存目录，请重新打开", "Cannot verify the saved catalog. Reopen the panel.")
		}
		for _, item := range page.Items {
			if item.Model != "" {
				provider, _, ok := driver.SplitModelRef(item.Model)
				if !ok || provider != item.ProviderID {
					return nil, tr("模型目录与实例不一致", "Model catalog does not match the instance.")
				}
			}
		}
		items = append(items, page.Items...)
		if page.NextCursor == "" {
			return items, ""
		}
		params.Cursor = page.NextCursor
		seen[params.Cursor] = true
	}
}

func (l uiLanguage) connectRead(ctx context.Context, c *coreclient.Client, id string) (localipc.ConfigView, string) {
	r, err := c.ConfigGet(ctx, localipc.ConfigGetParams{ProviderID: id})
	if err != nil {
		return localipc.ConfigView{}, l.connectError(err)
	}
	v := r.Config
	if v.State != "editable" && v.State != "missing" || v.SavedRevision == "" {
		return localipc.ConfigView{}, l.text("配置或 env 已损坏，请先修复，连接面板不会覆盖原文件", "Repair the damaged configuration or env first. Original files will be kept.")
	}
	return v, ""
}

func (t connectTarget) verify(ctx context.Context, c *coreclient.Client, revision string, keyWritten bool, l uiLanguage) string {
	tr := l.text
	// Standalone management writes end with the exact Core receipt. Only
	// selection or a subsequent credential write needs a fresh projection.
	if t.manage != "" && !t.addKey {
		return ""
	}
	if t.manage == "" {
		items, problem := l.connectCatalog(ctx, c)
		if problem != "" {
			return problem
		}
		if !slices.ContainsFunc(items, func(item localipc.CatalogItem) bool {
			return item.Enabled && item.ProviderID == t.id && item.Driver == t.driver && item.Model == t.ref
		}) {
			return tr("版本、实例或已保存目录不符，请重新打开核对", "Revision, instance or catalog mismatch. Reopen to check.")
		}
	}
	view, problem := l.connectRead(ctx, c, t.id)
	if problem != "" {
		return problem
	}
	p := view.Provider
	if revision == "" || view.SavedRevision != revision || view.State != "editable" || view.Main != t.main ||
		p == nil || t.manage == "" && !p.Enabled || p.ID != t.id {
		return tr("版本、实例或已保存目录不符，请重新打开核对", "Revision, instance or catalog mismatch. Reopen to check.")
	}
	if t.driver != driver.NativeID {
		if p.Driver != t.driver || t.driver == providerconfig.ACPDriver && p.ACPProfile != t.profile || !slices.Contains(p.ModelIDs, t.ref[len(t.id)+1:]) {
			return tr("官方连接与选用模型不符", "Official connection does not match the selected model.")
		}
		return ""
	}
	if p.Driver != "" || p.Options == nil {
		return tr("直连实例与保存目标不符", "API instance does not match the save target.")
	}
	if t.env != "" {
		cred := p.Options.APIKey
		if cred.Source != "env" || cred.Key != t.env {
			return tr("凭据引用已变化，未继续操作", "Credential reference changed. No further action taken.")
		}
		if t.addKey && (cred.ProcessOverride || cred.LocalSet != keyWritten || p.Options.URLRedacted) {
			return tr("请核对已有本地值、进程覆盖和目标，未自动替换", "Check local value, process override and target. No automatic replacement.")
		}
	}
	return ""
}

type connectOutcome struct {
	method, requestID string
	unknown           bool
	revision          string // confirmed configuration, before a missing credential
	problem           string
}

func (out *connectOutcome) failed(err error, l uiLanguage) {
	if problem, ok := errors.AsType[localipc.Error](err); ok && problem.Code == localipc.CodeRunUnresolved {
		out.unknown, out.requestID = true, problem.RequestID
		out.problem = l.text("写入结果未知，请核实原请求", "Write outcome unknown. Verify the original request.")
		return
	}
	out.problem = l.connectError(err)
}

func (plan connectPlan) save(ctx context.Context, c *coreclient.Client, secret string, l uiLanguage) (out connectOutcome) {
	tr := l.text
	t := plan.target
	out.method = plan.method()
	revision := plan.apply.ExpectedRevision
	var receipt localipc.ConfigWriteResult
	var err error
	if t.credential != "" {
		target := providerconfig.CredentialTarget{ProviderID: t.id, Field: "apiKey"}
		if t.header != "" {
			target.Field, target.Header = "headers", t.header
		}
		if t.credential == localipc.CredentialDelete {
			receipt, err = c.CredentialDeleteOnce(ctx, localipc.CredentialDeleteParams{ExpectedRevision: revision, Target: target, Key: t.env})
		} else if t.credential == localipc.CredentialSet && providerconfig.ValidPresetAPIKey(secret) {
			receipt, err = c.CredentialSetOnce(ctx, localipc.CredentialSetParams{ExpectedRevision: revision, Target: target, Key: t.env, Value: secret})
		} else {
			out.problem = tr("密钥未提交", "Key not submitted.")
			return
		}
		if err != nil {
			out.failed(err, l)
		} else {
			out.revision = receipt.ConfigWrite.SavedRevision
		}
		return
	}
	switch {
	case plan.init != nil:
		receipt, err = c.ConfigInitOnce(ctx, *plan.init)
	case len(plan.apply.Ops) > 0:
		if plan.fresh {
			// put_provider merges. Never point it at an existing instance, even if
			// a malformed or incomplete catalog omitted the requested ID.
			view, problem := l.connectRead(ctx, c, t.id)
			if problem != "" {
				out.problem = problem
				return
			}
			if view.State != "editable" || view.SavedRevision != revision || view.Provider != nil {
				out.problem = tr("配置版本冲突或实例已存在，未提交，请重新打开核对", "Revision conflict or instance already exists. Nothing submitted. Reopen to review.")
				return
			}
		}
		receipt, err = c.ConfigApplyOnce(ctx, plan.apply)
	}
	if err != nil {
		out.failed(err, l)
		return
	}
	if plan.init != nil || len(plan.apply.Ops) > 0 {
		revision = receipt.ConfigWrite.SavedRevision
	}
	out.revision = revision
	out.problem = t.verify(ctx, c, revision, false, l)
	if out.problem != "" || !t.addKey {
		if out.problem != "" && t.addKey && out.method != localipc.CredentialSet {
			out.problem = tr("配置已有保存回执，密钥未提交 · ", "Configuration save acknowledged. Key not submitted · ") + out.problem
		}
		return
	}
	// A cancelled view may receive the first receipt, but must never initiate
	// the second write. It can be completed later with a freshly entered key.
	out.method = localipc.CredentialSet
	if ctx.Err() != nil || !providerconfig.ValidPresetAPIKey(secret) || !c.Negotiated().Allows(localipc.CredentialSet) {
		out.problem = tr("密钥未提交", "Key not submitted.")
		return
	}
	receipt, err = c.CredentialSetOnce(ctx, localipc.CredentialSetParams{
		ExpectedRevision: revision, Target: providerconfig.CredentialTarget{ProviderID: t.id, Field: "apiKey"}, Key: t.env, Value: secret,
	})
	if err != nil {
		out.failed(err, l)
		if out.unknown {
			out.problem = tr("配置已保存，密钥待核实", "Configuration saved. Verify the key write.")
		}
		return
	}
	out.revision = receipt.ConfigWrite.SavedRevision
	out.problem = t.verify(ctx, c, out.revision, true, l)
	if out.problem != "" {
		out.problem = tr("密钥已有保存回执，", "Key save acknowledged. ") + out.problem
		out.method = ""
	}
	return
}

func (l uiLanguage) checkConnectReceipt(ctx context.Context, c *coreclient.Client, query localipc.GetCommandReceiptParams, t connectTarget) connectOutcome {
	tr := l.text
	if query.Method == localipc.ModelRuleSave {
		return l.modelRuleOutcome(query, c.CheckModelRuleSave(ctx, query, t.rulePreview))
	}
	out := connectOutcome{method: query.Method, requestID: query.RequestID, unknown: true, problem: tr("原写入尚未核实，保持锁定", "Original write unverified. Still locked.")}
	if !c.Negotiated().Allows(query.Method) || c.Negotiated().InstanceID != query.OriginInstance {
		return out
	}
	receipt, resolved, err := c.CheckConfigWrite(ctx, query)
	if !resolved {
		return out
	}
	if err != nil {
		return connectOutcome{method: query.Method, problem: l.connectError(err)}
	}
	revision := receipt.ConfigWrite.SavedRevision
	problem := t.verify(ctx, c, revision, query.Method == localipc.CredentialSet, l)
	if problem != "" {
		out.problem = tr("已收到回执，", "Receipt received. ") + problem + tr("，仍锁定", " Still locked.")
		return out
	}
	out = connectOutcome{method: query.Method, revision: revision}
	if t.addKey && query.Method != localipc.CredentialSet {
		out.problem = tr("原配置已核实，需重新输入密钥", "Original configuration verified. Re-enter the key.")
		out.method = localipc.CredentialSet
	}
	return out
}
