package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (c *Core) catalogSource(view string) (providerconfig.CatalogData, string, string, error) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return providerconfig.CatalogData{}, "", "", configFailure(err)
	}
	revision := in.Revision(c.configKey[:])
	if view == "running" && c.runtimeRevision == revision && in.ReferencesCurrent(c.snapshot) {
		return c.snapshot.Catalog(), "running", revision, nil
	}
	data, err := in.Catalog()
	if err != nil {
		return data, "", "", configFailure(err)
	}
	basis := "saved"
	if view == "running" {
		basis = "prospective"
	}
	return data, basis, revision, nil
}

func (c *Core) ConfigCatalog(p localipc.ConfigCatalogParams) (result localipc.ConfigCatalogResult, err error) {
	defer func() { c.recordConfig(diagnostics.ConfigCatalog, err, diagnostics.ProviderID{}) }()
	data, basis, revision, err := c.catalogSource(p.View)
	if err != nil {
		return result, err
	}
	cursor := func(index int) string {
		offset := strconv.Itoa(index)
		mac := hmac.New(sha256.New, c.configKey[:])
		mac.Write([]byte("catalog\x00" + p.View + "\x00" + basis + "\x00" + revision + "\x00" + offset))
		return offset + "." + hex.EncodeToString(mac.Sum(nil))
	}
	start := 0
	if p.Cursor != "" {
		raw, _, _ := strings.Cut(p.Cursor, ".")
		start, err = strconv.Atoi(raw)
		if err != nil || start <= 0 || !hmac.Equal([]byte(cursor(start)), []byte(p.Cursor)) {
			return result, localipc.CommandError("config_conflict")
		}
	}
	slices.SortFunc(data.Instances, func(a, b providerconfig.CatalogInstance) int { return strings.Compare(a.ID, b.ID) })
	result.Catalog = localipc.CatalogPage{View: p.View, Basis: basis, Main: data.Main, Models: data.Bindings, Items: []localipc.CatalogItem{}}
	// Reserve the largest request ID, cursor and result envelope. Charge the
	// actual escaped JSON for each item so even one large instance can page.
	base, _ := json.Marshal(result)
	budget := localipc.MaxPayloadBytes - len(base) - 256
	index := 0
	for _, inst := range data.Instances {
		keys := slices.Sorted(maps.Keys(inst.Models))
		if len(keys) == 0 {
			keys = []string{""}
		}
		for _, key := range keys {
			if index < start {
				index++
				continue
			}
			item := localipc.CatalogItem{DisplayName: inst.DisplayName, Enabled: inst.Enabled, UsageAccess: inst.UsageAccess, ProviderID: inst.ID, Driver: inst.Driver, Manual: inst.Manual,
				Name: inst.Models[key], Capabilities: c.catalogCapabilities(data, inst, key)}
			if key != "" {
				item.Model = inst.ID + "/" + key
				for _, level := range inst.Efforts[key] {
					step := localipc.CandidateStep{Driver: inst.Driver, Model: item.Model, Effort: level}
					if level != "" && step.ValidTurnTarget() {
						item.Efforts = append(item.Efforts, level)
					}
				}
			}
			encoded, _ := json.Marshal(item)
			if len(encoded)+1 > budget {
				if index == start {
					return localipc.ConfigCatalogResult{}, localipc.CommandError("receipt_too_large")
				}
				result.Catalog.NextCursor = cursor(index)
				return result, nil
			}
			budget -= len(encoded) + 1
			result.Catalog.Items = append(result.Catalog.Items, item)
			index++
		}
	}
	return result, nil
}

func blocked(reason string) localipc.Capability {
	return localipc.Capability{State: "blocked", Reason: reason}
}

func (c *Core) catalogCapabilities(data providerconfig.CatalogData, inst providerconfig.CatalogInstance, key string) localipc.CatalogCapabilities {
	if !inst.Enabled {
		b := blocked("instance_disabled")
		return localipc.CatalogCapabilities{Root: b, Plan: b, Explore: b, Child: b, HostTasks: b, Resume: b, Handoff: b, Web: b, Worktree: b}
	}
	a, known := c.drivers.lookup(inst.Driver)
	caps := a.caps
	var profileMissing bool
	requiresEmptyRules := inst.Driver == antigravity.ID
	if inst.Driver == providerconfig.ACPDriver {
		profile, ok := agentenv.DescribeACPProfile(inst.Profile)
		profileMissing = !ok
		limits := profile.Capabilities
		requiresEmptyRules = !limits.SystemPromptAppend
		caps.StrictPlan = caps.StrictPlan && limits.StrictPlan
		caps.HostTasks = caps.HostTasks && limits.HostTasks
		caps.CanBeChild = caps.CanBeChild && profile.Name == providerconfig.LocalCommandACPProfile
		caps.NeedsApprovalBridge = caps.NeedsApprovalBridge || limits.NeedsApprovalBridge
		caps.NativeResume = caps.NativeResume && limits.NativeResume
		caps.SupportsHandoff = caps.SupportsHandoff && limits.SupportsHandoff
	}
	requested := data.Permissions
	if !caps.HostTasks || data.Depth == 0 {
		requested &^= driver.Task
	}
	admit := func(mode driver.Mode, role string) localipc.Capability {
		if !known {
			return blocked("unknown_driver")
		}
		s := driver.Selection{Driver: inst.Driver, Provider: inst.ID, RequestedMode: mode, Role: role}
		selected, err := s.Admit(caps, driver.Admission{Ancestor: driver.AllEffects, Requested: requested, ApprovalBridge: c.bindInteractions != nil})
		if err == nil && a.checkSelection != nil {
			err = a.checkSelection(selected)
		}
		if err == nil && data.LimitedSteps {
			err = a.limitedSteps
		}
		if err != nil {
			var reason driver.SelectionError
			if errors.As(err, &reason) {
				return blocked(string(reason))
			}
			return blocked("permission_unsupported")
		}
		if a.kind == officialDriver && !c.log.Persistent() {
			return blocked("persistent_required")
		}
		if profileMissing {
			return blocked("acp_profile_required")
		}
		if key != "" && !validDriverModelID(inst.Driver, key) {
			return blocked("invalid_selection")
		}
		return localipc.Capability{State: "allowed", Reason: "supported"}
	}
	root := admit(driver.Agent, driver.RoleGeneral)
	out := localipc.CatalogCapabilities{Root: root, Plan: admit(driver.Plan, driver.RoleGeneral), Explore: admit(driver.Agent, driver.RoleExplore),
		Child: root, HostTasks: root, Resume: root, Handoff: root}
	if requiresEmptyRules && root.State == "allowed" {
		out.Root = localipc.Capability{State: "conditional", Reason: "empty_rules_required"}
		out.Resume, out.Handoff = out.Root, out.Root
		if inst.Driver == providerconfig.ACPDriver {
			out.Resume.Conditions = []string{"verified_rule_free_session"}
			if inst.Profile == providerconfig.LocalCommandACPProfile {
				out.Child, out.HostTasks = out.Root, out.Root
				out.Resume.Conditions = append(out.Resume.Conditions, "acp_resume_required")
			}
		}
	}
	if !caps.NativeResume {
		out.Resume = blocked("resume_unsupported")
	}
	if !caps.NativeResume || !caps.SupportsHandoff {
		out.Handoff = blocked("handoff_unsupported")
	}
	switch {
	case data.Permissions&driver.Task == 0:
		out.Child = blocked("task_disabled")
		out.HostTasks = out.Child
	case data.Depth == 0:
		out.Child = blocked("depth_limit")
		out.HostTasks = out.Child
	case data.Nodes <= 1:
		out.Child = blocked("node_limit")
		out.HostTasks = out.Child
	}
	if !caps.CanBeChild {
		out.Child = blocked("child_unsupported")
	}
	if !caps.HostTasks {
		out.HostTasks = blocked("host_tasks_unsupported")
	}
	out.Web = out.Child
	if !data.Web {
		out.Web = blocked("web_disabled")
	}
	switch {
	case out.Child.State == "blocked":
		out.Worktree = out.Child
	case !c.log.Persistent():
		out.Worktree = blocked("persistent_required")
	case a.kind != nativeDriver:
		out.Worktree = blocked("native_required")
	case requested&caps.Effects&driver.FileWrite == 0:
		out.Worktree = blocked("file_write_required")
	default:
		out.Worktree = localipc.Capability{State: "conditional", Reason: "git_workspace_required",
			Conditions: []string{"file_write_required", "no_nested_worktree", "shell_disabled", "mcp_disabled"}}
	}
	return out
}
