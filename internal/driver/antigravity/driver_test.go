package antigravity

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestPermissionTierDefaultsToFullWithInstanceConsent(t *testing.T) {
	s := driver.Selection{Driver: ID, Mode: driver.Agent, RequestedMode: driver.Agent, Permission: driver.MutatingEffects}
	for _, tc := range []struct {
		tier                         driver.PermissionTier
		instanceFull, approval, skip bool
	}{
		{"", true, false, true},
		{driver.TierWork, true, false, false},
		{driver.TierFull, false, false, false},
		{driver.TierFull, true, true, false},
		{driver.TierFull, true, false, true},
	} {
		s.PermissionTier = tc.tier
		args, mode := permissionArgs(nil, driver.TurnSpec{Selection: s, RequireApproval: tc.approval}, tc.instanceFull)
		if tc.skip && (len(args) != 1 || args[0] != "--dangerously-skip-permissions" || mode != "always-proceed") ||
			!tc.skip && (len(args) != 0 || mode != "request-review") {
			t.Fatalf("%+v: args %q, mode %q", tc, args, mode)
		}
	}
	s.PermissionTier = driver.TierPlan
	if err := CheckSelection(s); err != driver.StrictPlanUnsupported {
		t.Fatalf("plan = %v", err)
	}
	s.PermissionTier, s.PermissionRules.Restricted = driver.TierWork, true
	if err := CheckSelection(s); err != driver.OfficialPermissionUnavailable {
		t.Fatalf("unrepresentable policy = %v", err)
	}
}
