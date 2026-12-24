package driver

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	NativeID    = "native"
	RoleGeneral = "general"
	RoleExplore = "explore"
	RoleWeb     = "web"
)

// ModelSelectionPrompt is shared by the isolated official model queries.
func ModelSelectionPrompt(lang promptlang.Language) string {
	return lang.Text("从给定候选中选择一个模型。只返回要求的 JSON 对象。禁止执行任务或调用工具。",
		"Select one model from the supplied candidates. Return only the requested JSON object. Never perform the task or invoke tools.")
}

var rolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Official instances and diagnostic keys keep the original ASCII grammar.
func ValidMachineID(id string) bool { return rolePattern.MatchString(id) }

func ValidRole(role string) bool { return ValidProfileID(role) }

func BuiltinRole(role string) bool {
	return role == RoleGeneral || role == RoleExplore || role == RoleWeb
}

func SplitModelRef(ref string) (provider, model string, ok bool) {
	provider, model, ok = strings.Cut(ref, "/")
	ok = ok && SelectionValue(provider) && SelectionValue(model)
	return
}

func SelectionValue(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value)
}

// ValidOfficialText checks the text shared by official discovery and IPC.
func ValidOfficialText(s string) bool {
	return len(s) <= 256 && SelectionValue(s) && !strings.ContainsAny(s, "\\{}") &&
		!strings.HasPrefix(s, "/") && !strings.Contains(s, ":/") && !strings.Contains("/"+s+"/", "/../") &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

// OfficialDisplayName omits an unusable optional label from a CLI model row.
func OfficialDisplayName(raw any) string {
	name, _ := raw.(string)
	if !ValidOfficialText(name) {
		return ""
	}
	return name
}

var quotaLabel = regexp.MustCompile(`^[\pL\pN][\pL\pN ._()&+/-]{0,127}$`)

// QuotaLabel leaves the choice of a verified fallback ID to the caller.
func QuotaLabel(raw any) string {
	name, _ := raw.(string)
	if !quotaLabel.MatchString(name) {
		return ""
	}
	return name
}

type Mode string

const (
	Agent Mode = "agent"
	Plan  Mode = "plan"
)

func (m Mode) Valid() bool { return m == Agent || m == Plan }

// PermissionTier determines defaults within the effective tool mask.
type PermissionTier string

const (
	TierPlan PermissionTier = "plan"
	TierWork PermissionTier = "work"
	TierFull PermissionTier = "full"
)

func (t PermissionTier) Valid() bool { return t == TierPlan || t == TierWork || t == TierFull }

func (t PermissionTier) Mode() Mode {
	switch t {
	case TierPlan:
		return Plan
	case TierWork, TierFull:
		return Agent
	default:
		return ""
	}
}

// PermissionRuleSummary is comparable and contains no user paths, commands
// or MCP identifiers. DeniedTools is a sorted comma-separated list of built-in
// names only when all restrictions are unconditional denials of those tools.
type PermissionRuleSummary struct {
	SHA256      string `json:"sha256"`
	Restricted  bool   `json:"restricted"`
	DeniedTools string `json:"denied_tools,omitempty"`
}

// Permission contains the tool effects available to a turn. The zero value
// denies all four effects while still allowing tools that need none of them.
type Permission uint8

const (
	FileWrite Permission = 1 << iota
	Shell
	MCP
	Task

	MutatingEffects = FileWrite | Shell | MCP
	AllEffects      = MutatingEffects | Task
)

// WorkflowPolicy describes the permission masks a workflow node can enforce.
// An ordinary task bridge alone does not implement the workflow protocol.
type WorkflowPolicy uint8

const (
	NoWorkflow WorkflowPolicy = iota
	WorkflowScoped
	WorkflowRequiresMutating // Agent requires all three mutating effects.
)

func (p WorkflowPolicy) Supported() bool {
	return p == WorkflowScoped || p == WorkflowRequiresMutating
}

type Capabilities struct {
	Modes      []Mode
	Effects    Permission
	StrictPlan bool
	// PermissionRules requires a driver-specific check of supported rules.
	PermissionRules     bool
	NeedsApprovalBridge bool
	InheritedApproval   bool // Can enforce a parent's approval policy, beyond forwarding requests.
	CanBeChild          bool
	HostTasks           bool
	Workflow            WorkflowPolicy
	Registration        ToolRegistration
	ContextRecall       bool
	TaskNotebook        bool
	NativeResume        bool
	TextContext         bool // Accepts a confirmed text handoff alongside the new input.
	DeliveryReceipt     bool // Can acknowledge that exact handoff on the selected thread.
	StructuredHistory   bool
	SupportsHandoff     bool // Summary for callers displaying text handoff support.
	ProgressProof       bool // Can verify the last completed turn before a handoff resume.
	// ImageInput requires positive count and per-image ceilings. The
	// optional request ceiling covers the entire encoded payload.
	ImageInput           bool
	MaxImagesPerTurn     int
	MaxImageBytes        int
	MaxImageRequestBytes int
	ContextUsage         bool
	PlanUpdates          bool
	CommandUpdates       bool
	Notifications        bool
	ImageOutput          bool
	VideoInput           bool
}

func (c Capabilities) AcceptsHandoff() bool {
	return c.TextContext && c.DeliveryReceipt
}

func (c Capabilities) CanSupervise() bool {
	return c.Workflow.Supported() && c.HostTasks && c.Effects&Task != 0
}

func (c Capabilities) CanRunPlanet() bool {
	return c.Workflow.Supported() && c.CanBeChild
}

// Selection is the non-sensitive binding recorded for a committed turn.
type Selection struct {
	Driver          string                `json:"driver"`
	Provider        string                `json:"provider"`
	Model           string                `json:"model"`
	Role            string                `json:"role"`
	RequestedMode   Mode                  `json:"requested_mode"`
	Mode            Mode                  `json:"effective_mode"`
	Permission      Permission            `json:"effective_permission"`
	PermissionTier  PermissionTier        `json:"permission_tier,omitempty"`
	PermissionRules PermissionRuleSummary `json:"permission_rules,omitzero"`
	BackendRef      string                `json:"backend_ref"`
}

func (s Selection) EffectiveTier() PermissionTier {
	if s.Mode == Plan || s.RequestedMode == Plan || s.Role == RoleExplore {
		return TierPlan
	}
	if s.PermissionTier == "" {
		return TierFull
	}
	return s.PermissionTier
}

// CheckPermissionCeiling applies to children, workflow successors and replacement
// candidates. A different rule set cannot be proven narrower from its hash.
func (s Selection) CheckPermissionCeiling(limit Selection) error {
	tier, ceiling := s.EffectiveTier(), limit.EffectiveTier()
	if !tier.Valid() || !ceiling.Valid() {
		return InvalidSelection
	}
	if s.Permission&^limit.Permission != 0 || s.PermissionRules != limit.PermissionRules ||
		tier == TierFull && ceiling != TierFull || ceiling == TierPlan && tier != TierPlan {
		return PermissionEscalation
	}
	return nil
}

// CheckOfficialTier is also used by Open/Resume without Core admission.
func (s Selection) CheckOfficialTier() error {
	if !s.EffectiveTier().Valid() {
		return InvalidSelection
	}
	if s.EffectiveTier() == TierPlan {
		return StrictPlanUnsupported
	}
	return nil
}

// FullAccess intersects the effective tier with instance and parent limits.
func (s TurnSpec) FullAccess(instanceFull bool) bool {
	return instanceFull && !s.RequireApproval && s.Selection.EffectiveTier() == TierFull
}

type SelectionError string

func (e SelectionError) Error() string { return string(e) }

const (
	InvalidSelection      SelectionError = "invalid_selection"
	UnknownDriver         SelectionError = "unknown_driver"
	UnknownProvider       SelectionError = "unknown_provider"
	UnknownModel          SelectionError = "unknown_model"
	UnknownRole           SelectionError = "unknown_role"
	ModelUnavailable      SelectionError = "model_unavailable"
	BindingMismatch       SelectionError = "binding_mismatch"
	PermissionEscalation  SelectionError = "permission_escalation"
	StrictPlanUnsupported SelectionError = "strict_plan_unsupported"
	PermissionUnsupported SelectionError = "permission_unsupported"
	ApprovalUnavailable   SelectionError = "approval_unavailable"
	ResumeUnsupported     SelectionError = "resume_unsupported"

	OfficialPermissionUnavailable SelectionError = "official_permission_unavailable"
)

type Admission struct {
	Ancestor       Permission
	Requested      Permission
	NodeLimit      *Permission
	Ceiling        *Selection // prior admission or parent, including tier and rule digest
	ExplicitMode   bool
	Resume         bool
	ApprovalBridge bool
}

// Admit applies the same mode and permission rules to a root or a leaf.
func (s Selection) Admit(c Capabilities, a Admission) (Selection, error) {
	if s.PermissionTier != "" {
		if !s.PermissionTier.Valid() {
			return Selection{}, InvalidSelection
		}
		if s.RequestedMode == "" || s.RequestedMode == Agent && s.PermissionTier == TierPlan {
			s.RequestedMode = s.PermissionTier.Mode()
		}
	}
	if !s.RequestedMode.Valid() {
		return Selection{}, InvalidSelection
	}
	ancestor := a.Ancestor
	if a.Ceiling != nil {
		ancestor &= a.Ceiling.Permission
		if a.Ceiling.EffectiveTier() == TierPlan {
			ancestor &^= MutatingEffects
		}
	}
	wanted := a.Requested
	if s.RequestedMode == Plan || s.Role == RoleExplore {
		wanted &^= MutatingEffects
	}
	if a.NodeLimit != nil {
		ancestor &= *a.NodeLimit
		if a.ExplicitMode && wanted&^ancestor != 0 {
			return Selection{}, PermissionEscalation
		}
	}
	s.Mode = s.RequestedMode
	if s.Role == RoleExplore || ancestor&MutatingEffects == 0 {
		s.Mode = Plan
	}
	s.Permission = ancestor & wanted & c.Effects
	if s.PermissionTier != "" {
		s.PermissionTier = s.EffectiveTier()
	}
	if a.Ceiling != nil {
		if err := s.CheckPermissionCeiling(*a.Ceiling); err != nil {
			return Selection{}, err
		}
	}
	if s.Mode == Plan && (!c.StrictPlan || !slices.Contains(c.Modes, Plan)) {
		return Selection{}, StrictPlanUnsupported
	}
	if s.Permission != ancestor&wanted || !slices.Contains(c.Modes, s.Mode) {
		return Selection{}, PermissionUnsupported
	}
	if s.PermissionRules.Restricted && !c.PermissionRules {
		return Selection{}, OfficialPermissionUnavailable
	}
	if c.NeedsApprovalBridge && !a.ApprovalBridge {
		return Selection{}, ApprovalUnavailable
	}
	if a.Resume && !c.NativeResume {
		return Selection{}, ResumeUnsupported
	}
	return s, nil
}
