package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// turn_rules advances by one start, not by task ID. A candidate change can
// add another start for the same task. Receipts are current at read time.
func (q inspectQuery) reviewRules(ctx context.Context, c *coreclient.Client, tree string) (inspectPage, error) {
	rows, err := c.TurnRules(ctx, localipc.TurnRulesParams{TreeID: tree, RunID: q.run, AfterSeq: q.offset})
	if err != nil {
		return inspectPage{}, err
	}
	page := inspectPage{title: q.lang.text("规则来源", "Rule sources"), note: q.lang.text("按起始序号翻页 · 回执以查询时为准", "Page by start sequence · Receipts as of query time"), empty: q.lang.text("未读到本轮起始记录，规则信息可能缺失", "Missing turn start. Rules may be incomplete.")}
	if len(rows) == 0 {
		if q.offset > 0 {
			page.empty = q.lang.text("已读完本轮规则记录", "End of rule records for this turn")
		}
		return page, nil
	}
	r := rows[0]
	if len(rows) != 1 || !coreID.MatchString(r.TaskID) || r.StartSeq <= q.offset ||
		q.offset == 0 && (r.TaskID != tree || q.admission > 0 && r.StartSeq != q.admission) {
		return inspectPage{}, localipc.Error{Code: localipc.CodeInvalidResult}
	}
	if r.StartSeq > q.head {
		if q.offset > 0 {
			page.empty = q.lang.text("已读完原范围，R 从最新树头重新核对", "Original range complete. R to recheck from latest head.")
			return page, nil
		}
		return inspectPage{}, localipc.Error{Code: localipc.CodeHeadConflict}
	}
	start := q.lang.text("尝试起始", "Attempt start")
	if q.offset == 0 {
		start = q.lang.text("轮次起始", "Turn start")
	}
	state := map[string]string{
		driver.RulesApplied:  q.lang.text("已应用 · 收到本次尝试的回执，不能据此判断模型是否遵循", "Applied · Attempt receipt received. This does not prove model compliance."),
		driver.RulesPrepared: q.lang.text("已准备 · 暂无应用回执", "Prepared · No application receipt yet"),
		driver.RulesEmpty:    q.lang.text("空规则", "Empty rules"), localipc.RulesUnrecorded: q.lang.text("未记录", "Unrecorded"),
	}[r.State]
	lines := []string{fmt.Sprintf("%s · %s #%d", q.lang.taskName(tree, r.TaskID), start, r.StartSeq), state, q.lang.text("任务 ", "Task ") + r.TaskID, q.lang.text("轮次 ", "Turn ") + q.run}
	if r.State != localipc.RulesUnrecorded {
		evidence, ok := q.lang.reviewRuleEvidence(r)
		if !ok {
			return inspectPage{}, localipc.Error{Code: localipc.CodeInvalidResult}
		}
		lines = append(lines, evidence...)
	}
	page.full = true
	page.items = []inspectItem{{body: strings.Join(lines, "\n")}}
	if r.StartSeq < q.head {
		page.next = r.StartSeq
	}
	return page, nil
}

var reviewLevels = map[driver.RuleLevel]string{
	driver.GlobalRules: "全局默认", driver.GlobalProviderRules: "全局提供方", driver.GlobalModelRules: "全局模型", driver.GlobalRoleRules: "全局职责",
	driver.ProfileRules: "角色模板", driver.TurnRules: "本轮临时提示词",
	driver.ProjectRules: "项目默认", driver.ProjectProviderRules: "项目提供方", driver.ProjectModelRules: "项目模型", driver.ProjectRoleRules: "项目职责",
}

// The wire carries an opaque summary. Only render the public provenance
// fields. Delivery.State describes preparation, not the later receipt.
func (l uiLanguage) reviewRuleEvidence(r localipc.TurnRuleRecord) ([]string, bool) {
	var s driver.RuleSummary
	if len(r.Rules) > driver.MaxRuleSummaryBytes || json.Unmarshal(r.Rules, &s) != nil ||
		s.Sources == nil || s.Overrides == nil || !driver.ValidProfileRevision(s.SHA256) || s.Bytes < 0 ||
		(r.State == driver.RulesEmpty) != (s.Bytes == 0) {
		return nil, false
	}
	initial := driver.RulesPrepared
	if r.State == driver.RulesEmpty {
		initial = driver.RulesEmpty
	}
	method := map[string]string{driver.DriverInput: l.text("驱动输入", "Driver input"), driver.NativeSystemPrompt: l.text("原生系统提示词", "Native system prompt")}[s.Delivery.Method]
	if method == "" || s.Delivery.State != initial {
		return nil, false
	}
	truncation := l.text("未截断", "Complete")
	if s.Truncated {
		truncation = l.text("已截断", "Truncated")
	}
	lines := []string{fmt.Sprintf(l.text("%s · %s · %d 字节", "%s · %s · %d bytes"), method, truncation, s.Bytes)}
	for _, src := range s.Sources {
		if reviewLevels[src.Level] == "" || src.File == "" || src.KeptRunes < 0 || src.KeptRunes > src.MergedRunes ||
			(src.Level == driver.ProfileRules) != (src.ProfileRef != nil) {
			return nil, false
		}
		lines = append(lines, fmt.Sprintf(l.text("%s · %s · 合并 %d 字 · 保留 %d 字", "%s · %s · Merged %d characters · Kept %d"), l.text(reviewLevels[src.Level], string(src.Level)), src.File, src.MergedRunes, src.KeptRunes))
		if ref := src.ProfileRef; ref != nil {
			lines = append(lines, fmt.Sprintf("%s · %s · %s", ref.Scope, ref.ProfileID, ref.Revision))
		}
	}
	for _, override := range s.Overrides {
		if !driver.ValidRuleBlockName(override.Name) || reviewLevels[override.From] == "" || reviewLevels[override.To] == "" {
			return nil, false
		}
		action := l.text("覆盖", "Override")
		if override.Cleared {
			action = l.text("清除", "Clear")
		}
		lines = append(lines, fmt.Sprintf("%s %s · %s → %s", action, override.Name, l.text(reviewLevels[override.From], string(override.From)), l.text(reviewLevels[override.To], string(override.To))))
	}
	if len(s.Overrides) == 0 {
		lines = append(lines, l.text("无命名块覆盖", "No named block overrides"))
	}
	return append(lines, "SHA-256 "+s.SHA256), true
}
