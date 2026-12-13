package agentprofile

import (
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestResolveCompleteTemplateAndPinnedReference(t *testing.T) {
	global, err := Decode([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	global.InitialPrompt = "global"
	global.Mode, global.PermissionCeiling = driver.Agent, []string{"file_write", "task"}
	workspace := global
	workspace.InitialPrompt = "workspace"
	workspace.Binding = Binding{Driver: driver.NativeID, Model: "router/vendor/model"}
	workspace.InputModalities = []string{Image}
	project := workspace
	project.InitialPrompt = ""
	project.Mode, project.PermissionCeiling = driver.Plan, []string{}
	project.InputModalities = nil
	layers := Layers{Global: &global, Workspace: &workspace, Project: &project}
	id := global.ProfileID
	p, ref, err := layers.Resolve(id, nil)
	if err != nil || ref.Scope != driver.ProjectScope || p.InitialPrompt != "" || p.Permissions() != 0 ||
		p.Mode != driver.Plan || p.CheckModalities() != nil || p.Binding != workspace.Binding {
		t.Fatalf("effective = %+v, %+v, %v", p, ref, err)
	}
	if _, same, err := layers.Resolve(id, &ref); err != nil || same != ref {
		t.Fatalf("current reference: %+v, %v", same, err)
	}
	conflict := func(pin driver.ProfileRef) {
		t.Helper()
		if _, _, err := layers.Resolve(id, &pin); !errors.Is(err, driver.ProfileConflict) {
			t.Fatalf("expected conflict for %+v, got %v", pin, err)
		}
	}
	shadowed := ref
	shadowed.Scope = driver.WorkspaceScope
	conflict(shadowed)
	project.DisplayName = "Renamed"
	conflict(ref)
	project.State = Archived
	conflict(ref)
	p, host, err := layers.Resolve(id, nil)
	if err != nil || host.Scope != driver.WorkspaceScope || p.InitialPrompt != "workspace" {
		t.Fatalf("after archive: %+v, %+v, %v", p, host, err)
	}
	layers.Workspace = nil
	conflict(host)
	_, fallback, err := layers.Resolve(id, nil)
	if err != nil || fallback.Scope != driver.GlobalScope {
		t.Fatalf("after deletion: %+v, %v", fallback, err)
	}
	global.State = Archived
	conflict(fallback)
	if _, _, err := layers.Resolve(id, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no active profile: %v", err)
	}
}

func TestProjectCannotBypassNearestActiveHost(t *testing.T) {
	host, err := Decode([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	host.Binding = Binding{Driver: driver.NativeID, Model: "router/vendor/model"}
	host.Worktree = Isolated
	host.PermissionCeiling = []string{"task"}
	global := host
	global.Mode = driver.Agent
	global.PermissionCeiling = []string{"shell", "task"}
	for name, change := range map[string]func(*ProfileV1){
		"mode":       func(p *ProfileV1) { p.Mode = driver.Agent },
		"permission": func(p *ProfileV1) { p.PermissionCeiling = []string{"shell"} },
		"instance":   func(p *ProfileV1) { p.Binding.Model = "other/vendor/model" },
		"driver":     func(p *ProfileV1) { p.Binding.Driver = "other" },
		"slot":       func(p *ProfileV1) { p.Binding = Binding{Slot: DefaultSlot} },
		"worktree":   func(p *ProfileV1) { p.Worktree = Inherit },
		"role":       func(p *ProfileV1) { p.Role = driver.RoleGeneral },
		"kind":       func(p *ProfileV1) { p.Kind = Star },
	} {
		t.Run(name, func(t *testing.T) {
			project := host
			change(&project)
			id := project.ProfileID
			standalone := Layers{Project: &project}
			_, ref, err := standalone.Resolve(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			layers := Layers{Global: &global, Workspace: &host, Project: &project}
			for _, pin := range []*driver.ProfileRef{nil, &ref} {
				if _, _, err := layers.Resolve(id, pin); !errors.Is(err, driver.PermissionEscalation) && !errors.Is(err, driver.BindingMismatch) {
					t.Fatalf("invalid override with pin %+v: %v", pin, err)
				}
			}
		})
	}
	host.State = Archived
	project := global
	project.PermissionCeiling = []string{"file_write"}
	layers := Layers{Global: &global, Workspace: &host, Project: &project}
	if _, _, err := layers.Resolve(global.ProfileID, nil); !errors.Is(err, driver.PermissionEscalation) {
		t.Fatalf("archived workspace hid global ceiling: %v", err)
	}
	project = global
	project.InitialPrompt = "project"
	if p, _, err := layers.Resolve(global.ProfileID, nil); err != nil || p.InitialPrompt != project.InitialPrompt {
		t.Fatalf("legal prompt override: %+v, %v", p, err)
	}
	project.ProfileID = "other"
	if _, _, err := layers.Resolve(global.ProfileID, nil); err == nil {
		t.Fatal("accepted mismatched target ID")
	}
	project = global
	project.Mode = "bad"
	if _, _, err := layers.Resolve(global.ProfileID, nil); err == nil {
		t.Fatal("ignored damaged project profile")
	}
}
