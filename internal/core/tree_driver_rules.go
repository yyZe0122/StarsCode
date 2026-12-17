package core

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type v2UsageRule uint8

const (
	v2UntrackedUsage v2UsageRule = iota
	v2AdditiveUsage
	v2InterruptedUsage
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
	contextRecall      bool
	handoff            bool
	requireInteraction bool
	approvalOnly       bool
	usage              v2UsageRule
	profile            acpProfileRecord
	validRef           func(string) bool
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
		extensions: driver.Capabilities{ImageInput: true, MaxImagesPerTurn: providerapi.MaxImagesPerTurn, MaxImageBytes: providerapi.MaxInputImageBytes, VideoInput: true, ContextUsage: true},
		name:       "Native", canBeChild: true, hostTasks: true, contextRecall: true, handoff: true, validRef: idPattern.MatchString,
	},
	"codex": {
		extensions: driver.Capabilities{ImageInput: true, MaxImagesPerTurn: 16, MaxImageBytes: 10 << 20, ContextUsage: true},
		name:       "Codex", official: true, canBeChild: true, hostTasks: true, contextRecall: true, handoff: true,
		validRef: v2OfficialRef.MatchString, checkSelection: checkV2OfficialSelection, usage: v2AdditiveUsage,
	},
	"claude": {
		extensions: driver.Capabilities{ImageInput: true, MaxImagesPerTurn: 16, MaxImageBytes: 5 << 20, MaxImageRequestBytes: 20 << 20,
			ContextUsage: true, Notifications: true},
		name: "Claude Code", official: true, canBeChild: true, hostTasks: true, contextRecall: true, handoff: true, requireInteraction: true,
		validRef: v2OfficialRef.MatchString, checkSelection: checkV2OfficialSelection, usage: v2InterruptedUsage,
	},
	v2ACPDriver: {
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
		name: "Antigravity CLI", official: true, handoff: true, usage: v2NoUsage,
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
