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
func connectError(err error) string {
	problem, _ := errors.AsType[localipc.Error](err)
	switch problem.Code {
	case "config_exists", "config_conflict":
		return "配置版本冲突，请重新打开核对，未覆盖或重试"
	case "config_invalid", "config_error":
		return "配置无效，请核对实例、程序路径、模型与绑定"
	case "config_in_use":
		return "配置仍在使用，请检查模型绑定或正在进行的更新"
	case "credential_in_use":
		return "环境变量被共用，请使用独立变量"
	case "credential_invalid", "credential_unavailable":
		return "凭据不可用，请核对引用与本地值"
	case "unsupported_command", "forbidden", "instance_changed":
		return "连接或授权已变更，请重新打开"
	case "auth_required":
		return "需要登录，请在官方程序中完成"
	case "config_unsafe", "config_io_error":
		return "无法安全访问配置，请检查文件及权限"
	case "inspection_busy", "rate_limited":
		return "查询繁忙或受限，请稍后再试"
	case "remote_unavailable", "redirect_blocked", "response_invalid", "response_too_large":
		return "模型列表请求失败，仍可手填"
	}
	return "操作未完成，请检查 Core 连接和授权"
}

// The catalog cursor is bound to its revision. Read config_get after the
// final page, since the first page itself carries no revision.
func connectCatalog(ctx context.Context, c *coreclient.Client) ([]localipc.CatalogItem, string) {
	params := localipc.ConfigCatalogParams{View: "saved"}
	var items []localipc.CatalogItem
	seen := map[string]bool{}
	for {
		result, err := c.ConfigCatalog(ctx, params)
		if err != nil {
			return nil, connectError(err)
		}
		page := result.Catalog
		if page.View != "saved" || page.Basis != "saved" || seen[page.NextCursor] || page.NextCursor != "" && len(page.Items) == 0 {
			return nil, "无法核对已保存目录，请重新打开"
		}
		for _, item := range page.Items {
			if item.Model != "" {
				provider, _, ok := driver.SplitModelRef(item.Model)
				if !ok || provider != item.ProviderID {
					return nil, "模型目录与实例不一致"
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

func connectRead(ctx context.Context, c *coreclient.Client, id string) (localipc.ConfigView, string) {
	r, err := c.ConfigGet(ctx, localipc.ConfigGetParams{ProviderID: id})
	if err != nil {
		return localipc.ConfigView{}, connectError(err)
	}
	v := r.Config
	if v.State != "editable" && v.State != "missing" || v.SavedRevision == "" {
		return localipc.ConfigView{}, "配置或 env 已损坏，请先修复，连接面板不会覆盖原文件"
	}
	return v, ""
}

func (t connectTarget) verify(ctx context.Context, c *coreclient.Client, revision string, keyWritten bool) string {
	items, problem := connectCatalog(ctx, c)
	if problem != "" {
		return problem
	}
	view, problem := connectRead(ctx, c, t.id)
	if problem != "" {
		return problem
	}
	p := view.Provider
	if revision == "" || view.SavedRevision != revision || view.State != "editable" || view.Main != t.main ||
		p == nil || !p.Enabled || p.ID != t.id || !slices.ContainsFunc(items, func(item localipc.CatalogItem) bool {
		return item.Enabled && item.ProviderID == t.id && item.Driver == t.driver && item.Model == t.ref
	}) {
		return "版本、实例或已保存目录不符，请重新打开核对"
	}
	if t.driver != driver.NativeID {
		if p.Driver != t.driver || t.driver == providerconfig.ACPDriver && p.ACPProfile != providerconfig.KimiCodeACPProfile || !slices.Contains(p.ModelIDs, t.ref[len(t.id)+1:]) {
			return "官方连接与选用模型不符"
		}
		return ""
	}
	if p.Driver != "" || p.Options == nil {
		return "直连实例与保存目标不符"
	}
	if t.env != "" {
		cred := p.Options.APIKey
		if cred.Source != "env" || cred.Key != t.env {
			return "凭据引用已变化，未继续操作"
		}
		if t.addKey && (cred.ProcessOverride || cred.LocalSet != keyWritten || p.Options.URLRedacted) {
			return "请核对已有本地值、进程覆盖和目标，未自动替换"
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

func (out *connectOutcome) failed(err error) {
	if problem, ok := errors.AsType[localipc.Error](err); ok && problem.Code == localipc.CodeRunUnresolved {
		out.unknown, out.requestID = true, problem.RequestID
		out.problem = "写入结果未知，请核实原请求"
		return
	}
	out.problem = connectError(err)
}

func (plan connectPlan) save(ctx context.Context, c *coreclient.Client, secret string) (out connectOutcome) {
	t := plan.target
	out.method = plan.method()
	revision := plan.apply.ExpectedRevision
	var receipt localipc.ConfigWriteResult
	var err error
	switch {
	case plan.init != nil:
		receipt, err = c.ConfigInitOnce(ctx, *plan.init)
	case len(plan.apply.Ops) > 0:
		if plan.fresh {
			// put_provider merges. Never point it at an existing instance, even if
			// a malformed or incomplete catalog omitted the requested ID.
			view, problem := connectRead(ctx, c, t.id)
			if problem != "" {
				out.problem = problem
				return
			}
			if view.State != "editable" || view.SavedRevision != revision || view.Provider != nil {
				out.problem = "配置版本冲突或实例已存在，未提交，请重新打开核对"
				return
			}
		}
		receipt, err = c.ConfigApplyOnce(ctx, plan.apply)
	}
	if err != nil {
		out.failed(err)
		return
	}
	if plan.init != nil || len(plan.apply.Ops) > 0 {
		revision = receipt.ConfigWrite.SavedRevision
	}
	out.revision = revision
	out.problem = t.verify(ctx, c, revision, false)
	if out.problem != "" || !t.addKey {
		return
	}
	// A cancelled view may receive the first receipt, but must never initiate
	// the second write. It can be completed later with a freshly entered key.
	out.method = localipc.CredentialSet
	if ctx.Err() != nil || !providerconfig.ValidPresetAPIKey(secret) || !c.Negotiated().Allows(localipc.CredentialSet) {
		out.problem = "密钥未提交"
		return
	}
	receipt, err = c.CredentialSetOnce(ctx, localipc.CredentialSetParams{
		ExpectedRevision: revision, Target: providerconfig.CredentialTarget{ProviderID: t.id, Field: "apiKey"}, Key: t.env, Value: secret,
	})
	if err != nil {
		out.failed(err)
		return
	}
	out.revision = receipt.ConfigWrite.SavedRevision
	out.problem = t.verify(ctx, c, out.revision, true)
	if out.problem != "" {
		out.problem = "密钥已有保存回执，" + out.problem
		out.method = ""
	}
	return
}

func checkConnectReceipt(ctx context.Context, c *coreclient.Client, query localipc.GetCommandReceiptParams, t connectTarget) connectOutcome {
	out := connectOutcome{method: query.Method, requestID: query.RequestID, unknown: true, problem: "原写入尚未核实，保持锁定"}
	if !c.Negotiated().Allows(query.Method) || c.Negotiated().InstanceID != query.OriginInstance {
		return out
	}
	receipt, resolved, err := c.CheckConfigWrite(ctx, query)
	if !resolved {
		return out
	}
	if err != nil {
		return connectOutcome{method: query.Method, problem: connectError(err)}
	}
	revision := receipt.ConfigWrite.SavedRevision
	problem := t.verify(ctx, c, revision, query.Method == localipc.CredentialSet)
	if problem != "" {
		out.problem = "已收到回执，" + problem + "，仍锁定"
		return out
	}
	out = connectOutcome{method: query.Method, revision: revision}
	if t.addKey && query.Method != localipc.CredentialSet {
		out.problem = "原配置已核实，需重新输入密钥"
		out.method = localipc.CredentialSet
	}
	return out
}
