package tui

import "github.com/yyZe0122/starscode/v2/internal/localipc"

func (l uiLanguage) modelRuleProblem(err error) string {
	switch coreErrorCode(err) {
	case localipc.CodeConfigConflict, localipc.CodeProfileConflict:
		return l.text("版本冲突 · 未覆盖，请重新读取后对照草稿", "Revision conflict. Nothing overwritten. Reload and compare the draft.")
	case localipc.CodeInvalidInput, localipc.CodeRulesError:
		return l.text("规则无效，请核对正文、具名块和扫描结果", "Invalid rules. Check text, named blocks and scan results.")
	case localipc.CodeUnknownModel, localipc.CodeBindingMismatch:
		return l.text("目标模型或模板已变化，请重新核对", "Model or template changed. Check again.")
	case localipc.CodeCancelled:
		return l.text("已取消，未提交", "Cancelled. Nothing submitted.")
	}
	return l.connectError(err)
}

func modelRuleOutcome(query localipc.GetCommandReceiptParams, err error) connectOutcome {
	return uiLanguage(false).modelRuleOutcome(query, err)
}

func (l uiLanguage) modelRuleOutcome(query localipc.GetCommandReceiptParams, err error) connectOutcome {
	out := connectOutcome{method: query.Method, requestID: query.RequestID}
	if err != nil {
		out.unknown = coreErrorCode(err) == localipc.CodeRunUnresolved
		out.problem = l.modelRuleProblem(err)
		if out.unknown {
			out.problem = l.text("提示词写入待核实，请只查原请求", "Prompt write unverified. Check the original request only.")
		}
	}
	return out
}
