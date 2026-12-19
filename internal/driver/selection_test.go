package driver

import (
	"errors"
	"testing"
)

func TestAdmissionIntersectsPermissionsAndEnforcesCeiling(t *testing.T) {
	caps := Capabilities{Modes: []Mode{Agent, Plan}, Effects: AllEffects, StrictPlan: true, NativeResume: true}
	for _, tc := range []struct {
		name string
		mode Mode
		role string
		args Admission
		want Mode
		mask Permission
		err  error
	}{
		{"plan root keeps task", Plan, RoleGeneral, Admission{Ancestor: AllEffects, Requested: AllEffects}, Plan, Task, nil},
		{"explore always narrows", Agent, RoleExplore, Admission{Ancestor: AllEffects, Requested: AllEffects, ExplicitMode: true}, Plan, Task, nil},
		{"read-only ancestor", Agent, RoleGeneral, Admission{Ancestor: Task, Requested: MutatingEffects}, Plan, 0, nil},
		{"explicit restricted node escalation", Agent, RoleGeneral, Admission{Ancestor: AllEffects, Requested: MutatingEffects, NodeLimit: new(Permission(0)), ExplicitMode: true, Resume: true}, "", 0, PermissionEscalation},
		{"implicit restricted node continues", Agent, RoleGeneral, Admission{Ancestor: AllEffects, Requested: MutatingEffects, NodeLimit: new(Permission(0)), Resume: true}, Plan, 0, nil},
		{"subset of writable ancestor", Agent, RoleGeneral, Admission{Ancestor: FileWrite | MCP, Requested: FileWrite | Shell}, Agent, FileWrite, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := (Selection{RequestedMode: tc.mode, Role: tc.role}).Admit(caps, tc.args)
			if !errors.Is(err, tc.err) || selected.Mode != tc.want || selected.Permission != tc.mask {
				t.Fatalf("Admit = %+v, %v; want %s, %d, %v", selected, err, tc.want, tc.mask, tc.err)
			}
		})
	}
}

func TestPermissionTiersAndCandidateCeiling(t *testing.T) {
	caps := Capabilities{Modes: []Mode{Agent, Plan}, Effects: AllEffects, StrictPlan: true, PermissionRules: true, NativeResume: true}
	input := Admission{Ancestor: AllEffects, Requested: AllEffects}
	for _, tc := range []struct {
		selection Selection
		tier      PermissionTier
		mode      Mode
		mask      Permission
	}{
		{Selection{RequestedMode: Agent}, TierFull, Agent, AllEffects},
		{Selection{RequestedMode: Plan, PermissionTier: TierFull}, TierPlan, Plan, Task},
		{Selection{PermissionTier: TierPlan}, TierPlan, Plan, Task},
		{Selection{PermissionTier: TierWork}, TierWork, Agent, AllEffects},
		{Selection{PermissionTier: TierFull}, TierFull, Agent, AllEffects},
		{Selection{PermissionTier: TierFull, Role: RoleExplore}, TierPlan, Plan, Task},
	} {
		got, err := tc.selection.Admit(caps, input)
		if err != nil || got.EffectiveTier() != tc.tier || got.Mode != tc.mode || got.Permission != tc.mask {
			t.Errorf("%+v => %+v, %v", tc.selection, got, err)
		}
	}
	if _, err := (Selection{RequestedMode: Agent, PermissionTier: "admin"}).Admit(caps, input); err != InvalidSelection {
		t.Fatal("unknown tier admitted", err)
	}
	first := Selection{RequestedMode: Agent, Mode: Agent, PermissionTier: TierWork, Permission: FileWrite, PermissionRules: PermissionRuleSummary{SHA256: "frozen", Restricted: true}}
	input.Ceiling = &first
	next := first
	next.Model = "other/model"
	if got, err := next.Admit(caps, input); err != nil || got.Permission != FileWrite {
		t.Fatal("candidate lost hard ceiling", got, err)
	}
	next.PermissionTier = TierFull
	if _, err := next.Admit(caps, input); err != PermissionEscalation {
		t.Fatal("candidate gained Full", err)
	}
	next.PermissionTier, next.PermissionRules = TierWork, PermissionRuleSummary{}
	input.Resume = true
	if _, err := next.Admit(caps, input); err != PermissionEscalation {
		t.Fatal("resume dropped restricted rules", err)
	}
	next = first
	first.Mode, first.Permission = Plan, Task
	if got, err := next.Admit(caps, input); err != nil || got.EffectiveTier() != TierPlan || got.Permission != Task {
		t.Fatal("child escaped Plan", got, err)
	}
}
