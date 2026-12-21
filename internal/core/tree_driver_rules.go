package core

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type v2UsageRule uint8

const (
	v2UntrackedUsage v2UsageRule = iota
	v2AdditiveUsage
	v2InterruptedUsage
	v2TurnUsage
	v2NoUsage
)

type v2DriverRule struct {
	// Published input ceilings and snapshot types. Live support is checked
	// separately before publication and may be narrower.
	extensions         driver.Capabilities
	name               string
	official           bool
	reclaim            bool // Non-official handles with a published reclamation record.
	canBeChild         bool
	hostTasks          bool
	drawing            bool
	contextRecall      bool
	handoff            bool
	nativeResume       bool // Published ordinary continuation path, independent of progress evidence.
	requireInteraction bool
	approvalOnly       bool
	usage              v2UsageRule
	profile            acpProfileRecord
	validRef           func(string) bool
	validProgress      func(driver.ResumePoint) bool
	registration       func(driver.HostTools, promptlang.Language) string
	checkSelection     func(driver.Selection) error
}

const (
	v2ACPDriver    = "acp"
	v2KimiProfile  = "kimi-code"
	v2LocalCommand = "local-command"
	v2Antigravity  = "antigravity"
)

type v2DriverRules map[string]v2DriverRule

var v2OfficialRef = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// These rules describe published v2 records. They are independent of the
// runtime registry, the supported launch profiles and the current capabilities.
var publishedV2DriverRules = v2DriverRules{
	driver.NativeID: {
		nativeResume:  true,
		extensions:    driver.Capabilities{ImageInput: true, MaxImagesPerTurn: providerapi.MaxImagesPerTurn, MaxImageBytes: providerapi.MaxInputImageBytes, VideoInput: true, ContextUsage: true},
		validProgress: driver.ResumePoint.NativeEvidence, name: "Native", canBeChild: true, hostTasks: true, drawing: true, contextRecall: true, handoff: true, validRef: idPattern.MatchString,
	},
	"codex": {
		nativeResume:  true,
		extensions:    driver.Capabilities{ImageInput: true, MaxImagesPerTurn: 16, MaxImageBytes: 10 << 20, ContextUsage: true},
		validProgress: driver.ResumePoint.CodexEvidence, registration: v2CodexRegistration,
		name: "Codex", official: true, canBeChild: true, hostTasks: true, drawing: true, contextRecall: true, handoff: true,
		validRef: v2OfficialRef.MatchString, checkSelection: checkV2OfficialSelection, usage: v2AdditiveUsage,
	},
	"claude": {
		nativeResume: true,
		extensions: driver.Capabilities{ImageInput: true, MaxImagesPerTurn: 16, MaxImageBytes: 5 << 20, MaxImageRequestBytes: 20 << 20,
			ContextUsage: true, Notifications: true},
		name: "Claude Code", official: true, canBeChild: true, hostTasks: true, drawing: true, contextRecall: true, handoff: true, requireInteraction: true,
		validRef: v2OfficialRef.MatchString, checkSelection: checkV2OfficialSelection, usage: v2InterruptedUsage,
	},
	v2ACPDriver: {
		nativeResume: true,
		extensions: driver.Capabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 10 << 20, MaxImageRequestBytes: 32 << 20,
			ContextUsage: true, PlanUpdates: true, CommandUpdates: true, Notifications: true},
		name: "ACP", official: true, canBeChild: true, hostTasks: true, handoff: true, requireInteraction: true, approvalOnly: true, usage: v2NoUsage,
		profile: acpProfileRecord{Name: v2KimiProfile, Version: "2.9.1"},
		validRef: func(ref string) bool {
			return ref != "" && len(ref) <= 4<<10 && utf8.ValidString(ref) && !strings.ContainsFunc(ref, unicode.IsControl)
		},
		// Task permission is gated separately by hostTasks on every admission.
		checkSelection: checkV2OfficialSelection,
	},
	v2Antigravity: {
		nativeResume: true, validProgress: driver.ResumePoint.AntigravityEvidence,
		name: "Antigravity CLI", official: true, handoff: true, usage: v2TurnUsage,
		validRef: idPattern.MatchString, checkSelection: checkV2RootOnlySelection,
	},
}

func checkV2RootOnlySelection(s driver.Selection) error {
	if s.Permission != driver.MutatingEffects {
		return driver.PermissionUnsupported
	}
	return checkV2OfficialSelection(s)
}

func checkV2OfficialSelection(s driver.Selection) error {
	if s.RequestedMode != driver.Agent || s.Mode != driver.Agent || s.Role == driver.RoleExplore {
		return driver.StrictPlanUnsupported
	}
	if s.Permission != driver.MutatingEffects && s.Permission != driver.AllEffects {
		return driver.PermissionUnsupported
	}
	return nil
}

func (r v2DriverRule) recordsReclaim() bool {
	return r.official || r.reclaim
}

func (r v2DriverRule) validReference(ref string) bool {
	if ref == "" || !utf8.ValidString(ref) {
		return false
	}
	if r.validRef != nil {
		return r.validRef(ref)
	}
	return driver.SelectionValue(ref)
}

func (rule v2DriverRule) checkOfficialStart(row startRecord, bound rootBackend, known bool) error {
	if row.OfficialScope != "" && (!rule.official || !ruleHashPattern.MatchString(string(row.OfficialScope))) {
		return errors.New("unexpected official authentication scope")
	}
	selected := driver.Selection(row.Selection)
	if known && bound.scope != row.OfficialScope {
		return errors.New("committed root changed its authentication scope")
	}
	if selected.Driver == v2Antigravity {
		_, model, _ := driver.SplitModelRef(selected.Model)
		if row.OfficialScope == "" || row.Rules == nil ||
			row.hasWorkflowHeader() || row.WorkflowAttempt != nil ||
			strings.HasPrefix(model, "-") || strings.ContainsFunc(model, unicode.IsControl) ||
			known && bound.agyConversationID == "" {
			return errors.New("invalid Antigravity root binding or missing conversation")
		}
	}
	return nil
}

func validAntigravityOutput(e driver.Event) bool {
	if e.Purpose != "" || e.IsSnapshot() || e.State != "" {
		return false
	}
	switch e.Type {
	case "usage":
		return e.Usage != nil && e.Tool == "" && e.Text == ""
	case "delta":
		// A whitespace-only fragment can separate two words or code lines.
		return e.Tool == "" && e.Text != "" && !sensitiveInput(e.Text)
	case "tool_start", "tool_progress", "tool_end":
		return e.Tool == "Antigravity tool" && e.Text == ""
	}
	return false
}

func checkV2HandoffConversation(selected driver.Selection, conversation string, resume bool, backends map[backendIdentity]rootBackend) error {
	if selected.Driver == v2Antigravity {
		if !v2OfficialRef.MatchString(conversation) {
			return errors.New("invalid Antigravity handoff conversation")
		}
		key := identityOf(selected)
		current := backends[key]
		if resume && current.agyConversationID != conversation {
			return errors.New("Antigravity resume changed the bound conversation")
		}
		// A new host reference alone cannot prove that the CLI opened a
		// new conversation. Instance aliases can share a login namespace.
		for id, bound := range backends {
			if bound.scope == current.scope && bound.agyConversationID == conversation && (!resume || id != key) {
				return errors.New("Antigravity handoff reused an existing conversation")
			}
		}
	} else if conversation != "" {
		return errors.New("unexpected Antigravity handoff conversation")
	}
	return nil
}

func checkV2Conversation(id, prior string, replies int, row finishRecord) error {
	if id != v2Antigravity || row.State != completed {
		if row.AgyConversationID != "" {
			return errors.New("unexpected Antigravity conversation")
		}
		return nil
	}
	if !v2OfficialRef.MatchString(row.AgyConversationID) || prior != "" && prior != row.AgyConversationID ||
		replies != 1 {
		return errors.New("missing or conflicting Antigravity reply or conversation")
	}
	return nil
}

// Only an ordinary local command can participate in host task dispatch.
// Its binding includes the profile and verified local scope, even on a child.
func localACPBinding(selected driver.Selection, scope officialScope, b sessionBinding) bool {
	_, model, _ := driver.SplitModelRef(selected.Model)
	identity := bindingHash(v2ACPDriver, selected.Provider, v2LocalCommand, "local", model, string(scope))
	return scope != "" && b.Identity == identity && b.AuthFields == "" && b.PermissionMode == "" &&
		b.HostTools.TaskRegistered == (selected.Permission&driver.Task != 0)
}

func (r v2DriverRule) checkHandoffProfile(row startRecord) error {
	if r.profile.Name != "" && (row.ACPProfile == nil ||
		*row.ACPProfile != r.profile && !row.ACPProfile.localCommand()) {
		return errors.New("ACP handoff requires a verified profile")
	}
	return nil
}

func (rule v2DriverRule) checkACPProfile(row startRecord, bound rootBackend, known bool) error {
	if rule.profile.Name == "" {
		if row.ACPProfile != nil {
			return errors.New("unexpected ACP profile on a non-ACP start")
		}
		return nil
	}
	p := row.ACPProfile
	if p == nil {
		return errors.New("missing committed ACP profile")
	}
	if p.localCommand() {
		if !localACPBinding(driver.Selection(row.Selection), row.OfficialScope, row.Binding) ||
			row.hasWorkflowHeader() || row.WorkflowAttempt != nil ||
			row.Rules == nil {
			return errors.New("invalid local-command ACP root")
		}
	} else if (*p != (acpProfileRecord{}) && *p != rule.profile) || row.Binding.ACPModeSHA256 != "" || row.Binding.TurnEffort != "" ||
		row.Selection.Permission&driver.Task != 0 || row.Binding.HostTools != (driver.HostTools{}) {
		return errors.New("invalid committed ACP profile, version or selectors")
	}
	if known && bound.acpProfile != *p {
		return errors.New("committed ACP root changed its profile")
	}
	return nil
}

func (b sessionBinding) registeredTools(selected driver.Selection) driver.HostTools {
	tools := b.HostTools
	// Before host_tools, Task on a committed official UUID already meant
	// the task tool was registered. It proves no other registration.
	if selected.Driver != v2ACPDriver && publishedV2DriverRules[selected.Driver].official && selected.Permission&driver.Task != 0 {
		tools.TaskRegistered = true
	}
	return tools
}

// Only v2 record fields participate here. Workflow-specific ceilings are
// checked with the workflow header. Live TurnSpec policies may evolve.
func (r v2DriverRule) validHostTools(b sessionBinding, selected driver.Selection, root bool) bool {
	tools := b.HostTools
	if tools == (driver.HostTools{}) {
		return true
	}
	if b.Identity == "" || tools.TaskBatchRegistered && (!tools.TaskRegistered || !tools.ListModelsRegistered) ||
		tools.RecallRegistered && (!root || !r.contextRecall || b.Candidate != nil) {
		return false
	}
	if selected.Driver == driver.NativeID {
		return !tools.TaskRegistered && !tools.ListModelsRegistered && !tools.GenerateImageRegistered
	}
	return r.official && r.hostTasks && tools.TaskRegistered == (selected.Permission&driver.Task != 0) &&
		(!tools.ListModelsRegistered || tools.TaskRegistered) && (!tools.GenerateImageRegistered || root && r.drawing)
}

// Frozen v2 digests of the ordered ordinary-root dynamicTools arrays. The
// zero language used the English definition. Changes to a live tool schema
// or description must never reinterpret an already committed registration.
func v2CodexRegistration(host driver.HostTools, lang promptlang.Language) string {
	if lang != "" && lang != promptlang.EN && lang != promptlang.ZH {
		return ""
	}
	switch host {
	case driver.HostTools{}:
		return lang.Text("4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945")
	case driver.HostTools{TaskRegistered: true}:
		return lang.Text("eddf1966c01594bff631b95b060045b446c9f0e38571328f245a5db26f126fe1", "586253001be00719f46291d732b1448bf79ce48fd072a7b381d20458b9af3862")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true}:
		return lang.Text("0fff818c147ca041938a9f536d62ced8c8e395db1dcb389df9335604fd1da938", "885da2b48ed62da32219a8b69dc93e3da0a71a5a2635257b6fa38d1437ec04a0")
	case driver.HostTools{GenerateImageRegistered: true}:
		return lang.Text("44e8619d43500ea64c21ed63386232379c50b0d814c15cfdc82bf4316a90bfca", "13f9b137f2ac039bb9a62d15e1f17f17b4ed642788d87875dc1a1811be6a6303")
	case driver.HostTools{TaskRegistered: true, GenerateImageRegistered: true}:
		return lang.Text("7f32decac34c0ef42e06a8297468dc243387aed54ce3b9ae3868f42455d1cea0", "b1b80fd5a35263e87ca9729a64961a17f843d0c2a48f764f6fb8ccf964e172d3")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true}:
		return lang.Text("eb7248a6975e2f96c5d2c5d0d0253a9b147fda3e112cd9b5ed41d81ed03243fe", "63998c03c2858185c9aee028408e8e8ba52e982cd9ae0f7c2e65bbf94186f21a")
	case driver.HostTools{RecallRegistered: true}:
		return lang.Text("7157ff2578ef6cd5674754649979f7e72ee10ed5987b14aa484fe69fae77de9f", "647c313f9d9d16e41b761df022f1b29aa01dca3446d8d30b35e3753a01b075a4")
	case driver.HostTools{TaskRegistered: true, RecallRegistered: true}:
		return lang.Text("b4b105d3530a37b0195df659ef198e24861a4fe66df25d9ff993c16a03043b5d", "0a2400b876ef2f0bab453fe7fa5f6de199b28205ff3f493fabc9df9647d82a72")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, RecallRegistered: true}:
		return lang.Text("f2c8e9c586bc2eea91d2dbd18e2b424d7379e229c0ccc30f64b02bae8ce5797c", "df6d445414117c12393392bd1ac02c0ddfacf8ec4b7351bc071a54abc26a3cc6")
	case driver.HostTools{GenerateImageRegistered: true, RecallRegistered: true}:
		return lang.Text("808a2d4e4674d82b884a8e497b998133fe9489ac5413788504bb9231a16915f0", "5ff46bb561ed0ce29ae405fcabfdfc3e120b3246e9e10315563d5353d212bc7b")
	case driver.HostTools{TaskRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}:
		return lang.Text("8aee613847f03707a0eb699c24b65da27527a5c8b481303cd1ed33076b77e7f0", "5849ef9817b009ab5f596399d1161f31696d5916aede0ce58880bc97feb6400e")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}:
		return lang.Text("b73b14cf0c0d99d57bd46bdcf94befa0390d112edf0798e1bbb272c34eb0057c", "60fc7d424bdbb393d6971ba01dd39ba9a91912a7952e4600f202096a87537a81")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true}:
		return lang.Text("e2bda3d245b888c241461cee9eb78d5c23d756a34026e17af1464a856d3402eb", "7fd76f7ea447f7b42e1f397153eb7ec356a443b716bc48048413630386ec0132")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true, GenerateImageRegistered: true}:
		return lang.Text("007ef7b668ce9592407d88e1675749f72628ca95982d6578ebc2b33abbadc427", "17f7305bdec547f9158b323956a8a0a7d9f68811f0ac571272fdc470ea944132")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true, RecallRegistered: true}:
		return lang.Text("92d58367615f285cf4bc0894245518d2773bb4c7636f0065648522eed9ebe1f6", "b290be7979d036135ba05eb38a37d3a14ac50f60366814463d01d0e6b7d81600")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}:
		return lang.Text("f9c4a8379057451d95d34da44153481220ac8879419332c636aa188fc58b94d1", "7cab9a82538d57a1798a7e316351f695b291f2eddcc766a19892ce07b5c4cfc0")
	}
	return ""
}

// Registration is evidence from Open. A later successful turn cannot
// supply it on behalf of a UUID opened without that evidence.
func (r v2DriverRule) checkRegistration(row startRecord, bound rootBackend, known bool) error {
	next := driver.Selection(row.Selection)
	matches := func(digest string, lang promptlang.Language) bool {
		host := row.Binding.registeredTools(next)
		return digest != "" && (digest == r.registration(host, lang) ||
			next.Driver == "codex" && codex.RetainedTaskRegistration(host, lang, digest))
	}
	if row.CodexToolsSHA256 == "" {
		if r.registration != nil && (row.Binding.HostTools.RecallRegistered ||
			row.Binding.HostTools.TaskBatchRegistered && row.Profile == (profileRecord{}) || bound.toolsSHA256 != "") &&
			(!known || !matches(bound.toolsSHA256, bound.registrationLanguage)) {
			return driver.BindingMismatch
		}
		return nil
	}
	if known || r.registration == nil || row.Profile != (profileRecord{}) || row.WorkflowAttempt != nil ||
		row.InputVersion != inputVersion || row.Binding.Identity == "" ||
		!matches(row.CodexToolsSHA256, row.PromptLanguage) {
		return errors.New("invalid initial Codex registrations")
	}
	return nil
}

func (r v2DriverRule) checkProgress(point driver.ResumePoint, prior rootBackend, reused bool) error {
	if r.validProgress == nil || !r.validProgress(point) {
		return errors.New("backend progress does not match the active root")
	}
	if r.registration != nil {
		if point.ToolsSHA256 != prior.toolsSHA256 || reused {
			return errors.New("Codex progress reused a turn or changed registrations")
		}
	} else if point.AntigravityEvidence() {
		if point.AgyStep <= prior.point.AgyStep {
			return errors.New("Antigravity progress did not advance")
		}
	} else if point.LastMessageID <= prior.point.LastMessageID {
		return errors.New("Native progress did not advance")
	}
	return nil
}

func (r v2DriverRule) checkOutputUsage(e driver.Event, prior providerapi.Usage, recorded bool) error {
	if e.Type == "usage" {
		if e.Purpose != "" && e.Purpose != "image" && (e.Purpose != "compact" || r.official) {
			return driver.BindingMismatch
		}
		if _, ok := addBackendUsage(providerapi.Usage{}, e.Usage); !ok || e.Tool != "" || e.Text != "" {
			return errors.New("invalid usage receipt")
		}
	} else if e.Usage != nil && e.Type != "task_end" {
		return errors.New("unexpected usage outside receipt")
	}
	if r.usage == v2NoUsage && (e.Type == "usage" || e.Usage != nil) {
		return fmt.Errorf("%s does not record billable usage", r.name)
	}
	if !r.official || e.Type != "usage" || e.Purpose == "image" {
		return nil
	}
	if r.usage == v2InterruptedUsage {
		return checkV2ClaudeUsage(prior, recorded, e.Usage)
	}
	if r.usage == v2TurnUsage {
		u := e.Usage
		const required = providerapi.UsageInput | providerapi.UsageOutput | providerapi.UsageCacheRead | providerapi.UsageTotal
		if recorded || u.Reported&required != required || u.Has(providerapi.UsageCacheWrite) || u.Cost != (providerapi.Cost{}) ||
			u.ReasoningTokens > u.OutputTokens || u.TotalTokens-u.PromptTokens() != u.OutputTokens {
			return errors.New("invalid or repeated Antigravity turn usage")
		}
	}
	if _, ok := addBackendUsage(prior, e.Usage); !ok {
		return errors.New("invalid committed backend usage")
	}
	return nil
}

func (rule v2DriverRule) checkFinishUsage(prior providerapi.Usage, recorded bool, interrupted bool, usage *providerapi.Usage) error {
	if usage == nil {
		if interrupted && rule.usage == v2InterruptedUsage && recorded {
			return errors.New("Claude interruption follows committed turn usage")
		}
		return nil
	}
	if rule.usage != v2InterruptedUsage || !interrupted {
		return errors.New("finish usage requires an official Claude interruption")
	}
	return checkV2ClaudeUsage(prior, recorded, usage)
}

func checkV2ClaudeUsage(prior providerapi.Usage, recorded bool, usage *providerapi.Usage) error {
	if recorded {
		return errors.New("repeated committed Claude turn usage")
	}
	if _, ok := addBackendUsage(prior, usage); !ok ||
		usage.Cost.Currency != "" && usage.Cost.Currency != "USD" ||
		usage.PromptTokens() > math.MaxInt64-usage.OutputTokens ||
		usage.Has(providerapi.UsageTotal) && usage.TotalTokens-usage.PromptTokens() < usage.OutputTokens {
		return errors.New("invalid committed Claude usage")
	}
	if total, complete := usage.ExclusiveTotal(); complete && (!usage.Has(providerapi.UsageTotal) || usage.TotalTokens != total) {
		return errors.New("invalid committed Claude usage")
	}
	return nil
}

func (r v2DriverRule) checkReclaim(state, scope, cause string) error {
	if !r.official && scope == "" && cause == "" {
		return nil
	}
	if !r.recordsReclaim() {
		return errors.New("unexpected process reclamation details")
	}
	switch scope {
	case proctree.Tree:
	case proctree.RootOnly, proctree.Unconfirmed:
		if cause == "" {
			return errors.New("incomplete process reclamation requires a cause")
		}
	default:
		return errors.New("invalid process reclamation scope")
	}
	if len(cause) > maxTurnErrorBytes || (state == completed && cause != "") {
		return errors.New("invalid committed reclamation error")
	}
	return nil
}

func addBackendUsage(total providerapi.Usage, delta *providerapi.Usage) (providerapi.Usage, bool) {
	if delta == nil || !delta.Reported.Valid() || !delta.Cost.Valid() {
		return total, false
	}
	if delta.Cost.Currency != "" {
		if total.Cost.Currency != "" && total.Cost.Currency != delta.Cost.Currency ||
			total.Cost.Micros > math.MaxInt64-delta.Cost.Micros {
			return total, false
		}
		total.Cost.Currency = delta.Cost.Currency
		total.Cost.Micros += delta.Cost.Micros
	}
	total.Reported |= delta.Reported
	for _, count := range []struct {
		total *providerapi.TokenCount
		delta providerapi.TokenCount
	}{
		{&total.TotalTokens, delta.TotalTokens},
		{&total.InputTokens, delta.InputTokens},
		{&total.OutputTokens, delta.OutputTokens},
		{&total.ReasoningTokens, delta.ReasoningTokens},
		{&total.CacheReadTokens, delta.CacheReadTokens},
		{&total.CacheWriteTokens, delta.CacheWriteTokens},
	} {
		if count.delta < 0 || *count.total > math.MaxInt64-count.delta {
			return total, false
		}
		*count.total += count.delta
	}
	return total, total.InputTokens <= math.MaxInt64-total.CacheReadTokens &&
		total.InputTokens+total.CacheReadTokens <= math.MaxInt64-total.CacheWriteTokens
}

func (r v2DriverRule) validBaseline(prev, next providerapi.Usage) bool {
	if r.usage != v2AdditiveUsage {
		return false
	}
	prev.Reported = 0
	_, valid := addBackendUsage(providerapi.Usage{}, &next)
	return valid && next.Reported == 0 && next.Cost == (providerapi.Cost{}) && next != prev &&
		next.TotalTokens >= prev.TotalTokens && next.InputTokens >= prev.InputTokens && next.OutputTokens >= prev.OutputTokens &&
		next.CacheReadTokens >= prev.CacheReadTokens && next.CacheWriteTokens >= prev.CacheWriteTokens && next.ReasoningTokens >= prev.ReasoningTokens
}
