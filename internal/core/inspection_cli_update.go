package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// The shared slot serializes preview publication, consumption and execution.
// A newer preview replaces the previous one. Nothing survives a Core restart.
const updateSlot = "official/update"

type cliUpdatePlan struct {
	report   localipc.OfficialCLIUpdateReport
	installs map[string]cliInstallation
	expires  time.Time
}

type cliInstallation struct {
	candidate agentenv.UpdateCandidate
	instance  providerconfig.OfficialInstance
}

func (c *Core) OfficialCLIUpdatePreview(ctx context.Context, p localipc.OfficialCLIUpdatePreviewParams) (result localipc.OfficialCLIUpdatePreviewResult, err error) {
	i, err := c.beginScopedInspection(ctx, updateSlot, p.ProviderID, p.TimeoutMS)
	if err != nil {
		return result, err
	}
	defer i.end()
	plan, err := i.planUpdates(p.ExpectedRevision)
	if err != nil {
		return result, i.updateFailure(err)
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	plan.report.PlanID = hex.EncodeToString(nonce[:])
	plan.report.CheckedAt = providerCheckedAt()
	plan.expires = time.Now().Add(5 * time.Minute)
	if !plan.report.Valid(false) {
		return result, localipc.CommandError("response_invalid")
	}
	if err := i.interrupted(); err != nil {
		return result, err
	}
	c.cliPreview = plan
	return localipc.OfficialCLIUpdatePreviewResult{OfficialCLIUpdatePreview: plan.report}, nil
}

func (c *Core) updateInputs(revision string) (providerconfig.Inputs, error) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := providerconfig.ReadInputs(c.configDir)
	if err != nil {
		return in, configFailure(err)
	}
	if revision != in.Revision(c.configKey[:]) {
		return in, localipc.CommandError("config_conflict")
	}
	return in, nil
}

func (i *inspection) planUpdates(revision string) (*cliUpdatePlan, error) {
	c := i.core
	in, err := c.updateInputs(revision)
	if err != nil {
		return nil, err
	}
	catalog, err := in.Catalog()
	if err != nil {
		return nil, configFailure(err)
	}
	slices.SortFunc(catalog.Instances, func(a, b providerconfig.CatalogInstance) int { return strings.Compare(a.ID, b.ID) })
	plan := &cliUpdatePlan{report: localipc.OfficialCLIUpdateReport{ProviderID: i.providerID, SavedRevision: revision,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, Items: []localipc.CLIUpdateItem{}}, installs: make(map[string]cliInstallation)}
	selected := ""
	if i.providerID != "" {
		n := slices.IndexFunc(catalog.Instances, func(e providerconfig.CatalogInstance) bool { return e.ID == i.providerID })
		if n < 0 {
			return nil, localipc.CommandError("unknown_provider")
		}
		e := catalog.Instances[n]
		if e.Driver == driver.NativeID {
			return nil, localipc.CommandError("unsupported")
		}
		if !e.Enabled {
			plan.report.Items = append(plan.report.Items, localipc.CLIUpdateItem{Product: e.Driver, ProviderIDs: []string{e.ID},
				InstallationKey: agentenv.InstallationKey("disabled:" + e.ID), Source: "unknown", SHA256: "not_applicable",
				State: "disabled", Reason: "disabled", Guidance: "review_settings", Failure: providerapi.NewFailure("instance_disabled")})
			return plan, nil
		}
	}
	workspaces := c.inspectionWorkspaces()
	// Share expensive native image reads only across identical selectors.
	cache := map[[4]string]agentenv.UpdateCandidate{}
	byKey := map[string]int{}
	count := 0
	for _, entry := range catalog.Instances {
		if !entry.Enabled || entry.Driver == driver.NativeID {
			continue
		}
		if err := i.interrupted(); err != nil {
			return nil, err
		}
		count++
		if count > localipc.MaxUpdateInstances {
			return nil, localipc.CommandError("response_too_large")
		}
		target, err := in.OfficialInspectionTarget(entry.ID)
		if err != nil {
			return nil, configFailure(err)
		}
		inst := *target.Official
		selector := [4]string{inst.Driver(), inst.ACPProfile(), inst.AuthMode(), inst.Executable()}
		candidate, ok := cache[selector]
		if !ok {
			candidate = agentenv.InspectUpdate(i.ctx, inst, c.configDir, workspaces)
			if candidate.Source != "unknown" {
				cache[selector] = candidate
			}
		}
		key := candidate.Key
		if entry.ID == i.providerID {
			selected = key
		}
		if n, ok := byKey[key]; ok {
			v := &plan.report.Items[n]
			v.ProviderIDs = append(v.ProviderIDs, entry.ID)
			// A single incompatible alias vetoes replacement for the entire install.
			if candidate.Product != v.Product || candidate.Reason != v.Reason || candidate.Version != v.Version || candidate.SHA256 != v.SHA256 || candidate.Target != v.TargetVersion {
				v.State, v.Reason, v.Guidance = "manual_only", "fixed_version", "review_settings"
				v.Failure = providerapi.OfficialFailure("agentenv", "version_mismatch")
			}
			continue
		}
		byKey[key] = len(plan.report.Items)
		plan.installs[key] = cliInstallation{candidate, inst}
		plan.report.Items = append(plan.report.Items, previewItem(entry.ID, candidate))
	}
	if selected != "" {
		plan.report.Items = []localipc.CLIUpdateItem{plan.report.Items[byKey[selected]]}
	}
	if err := i.interrupted(); err != nil {
		return nil, err
	}
	return plan, nil
}

func previewItem(id string, v agentenv.UpdateCandidate) localipc.CLIUpdateItem {
	item := localipc.CLIUpdateItem{InstallationKey: v.Key, ProviderIDs: []string{id}, Product: v.Product, Source: v.Source,
		Version: v.Version, SHA256: v.SHA256, TargetVersion: v.Target, State: "manual_only", Reason: v.Reason, Guidance: "official_installer"}
	switch v.Reason {
	case "supported_target":
		item.State, item.Guidance = "updatable", "confirm_npm"
	case "current":
		item.State, item.Guidance = "up_to_date", "none"
	case "unsupported":
		item.State, item.Guidance = "unsupported", "none"
	case "desktop_bundle":
		item.Guidance = "desktop_updater"
	case "missing":
		item.Failure = providerapi.NewFailure("executable_missing")
	case "unsafe":
		item.Failure = providerapi.NewFailure("executable_unsafe")
	case "unverified":
		item.Failure = providerapi.NewFailure("verification_unknown")
	case "digest_mismatch":
		item.Failure = providerapi.OfficialFailure("agentenv", "digest_mismatch")
	case "fixed_version":
		if v.Product == providerconfig.CodexDriver {
			item.Guidance = "review_settings"
		}
	}
	return item
}

func (c *Core) OfficialCLIUpdateApply(ctx context.Context, p localipc.OfficialCLIUpdateApplyParams) (result localipc.OfficialCLIUpdateApplyResult, err error) {
	i, err := c.beginBoundedInspection(ctx, updateSlot, "", p.TimeoutMS, localipc.UpdateTimeoutMS, 180000)
	if err != nil {
		return result, err
	}
	defer i.end()
	plan := c.cliPreview
	if plan == nil || p.PlanID != plan.report.PlanID || p.ExpectedRevision != plan.report.SavedRevision || !time.Now().Before(plan.expires) {
		return result, providerapi.WithFailure(localipc.CommandError("config_conflict"), providerapi.NewFailure("update_plan_invalid"))
	}
	c.cliPreview = nil // consume before any operation that could have side effects
	if _, err := c.updateInputs(p.ExpectedRevision); err != nil {
		return result, i.updateFailure(err)
	}
	report := plan.report
	report.Items = slices.Clone(report.Items)
	for n := range report.Items {
		item := &report.Items[n]
		if item.State != "updatable" {
			item.State = "skipped"
			continue
		}
		if err := i.applyInstallation(plan, item); err != nil {
			return result, i.updateFailure(err)
		}
	}
	report.CheckedAt = providerCheckedAt()
	if !report.Valid(true) {
		return result, localipc.CommandError("response_invalid")
	}
	return localipc.OfficialCLIUpdateApplyResult{OfficialCLIUpdateApply: report}, nil
}

func setUpdateFailure(item *localipc.CLIUpdateItem, state, reason, code string) {
	item.State, item.Reason, item.Guidance = state, reason, "check_again"
	item.Failure = providerapi.NewFailure(code)
	if reason == "installation_busy" {
		item.Guidance = "wait_until_idle"
	}
}

func (i *inspection) applyInstallation(plan *cliUpdatePlan, item *localipc.CLIUpdateItem) error {
	key := item.InstallationKey
	c := i.core
	release, err := c.reserveInstallation(key)
	if errors.Is(err, localipc.CommandError("inspection_busy")) {
		setUpdateFailure(item, "skipped", "installation_busy", "installation_busy")
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	fresh, err := i.planUpdates(plan.report.SavedRevision)
	if i.ctx.Err() != nil {
		updateInterrupted(item, i.ctx, false)
		return nil
	}
	if err != nil {
		return err
	}
	old := plan.installs[key]
	n := slices.IndexFunc(fresh.report.Items, func(v localipc.CLIUpdateItem) bool { return v.InstallationKey == key })
	if n < 0 || fresh.report.Items[n].State != "updatable" || !slices.Equal(fresh.report.Items[n].ProviderIDs, item.ProviderIDs) ||
		fresh.installs[key].candidate != old.candidate {
		setUpdateFailure(item, "skipped", "installation_changed", "installation_changed")
		return nil
	}
	workspaces := c.inspectionWorkspaces()
	if _, err := c.updateInputs(plan.report.SavedRevision); err != nil {
		return err
	}
	reason, started := old.candidate.Apply(i.ctx, old.instance, c.configDir, workspaces)
	verified := false
	if started {
		// Even a failed or interrupted installer may have modified files. Recheck
		// locally with a separate bounded grace period, without rerunning npm.
		check, cancel := context.WithTimeout(context.WithoutCancel(i.ctx), 5*time.Second)
		after := agentenv.InspectUpdate(check, old.instance, c.configDir, workspaces)
		cancel()
		item.AfterVersion, item.AfterSHA256 = after.Version, after.SHA256
		verified = after.Key == key && after.Source == "npm" && after.Reason == "current" &&
			after.SHA256 == "match" && after.Version == item.TargetVersion && after.Version != item.Version
	}
	switch {
	case i.ctx.Err() != nil:
		updateInterrupted(item, i.ctx, started)
	case reason == "installation_busy":
		setUpdateFailure(item, "skipped", reason, reason)
	case reason == "unsafe":
		setUpdateFailure(item, "failed", reason, "executable_unsafe")
	case reason == "process_start" || reason == "process_exit":
		item.State, item.Reason, item.Guidance = "failed", reason, "check_again"
		item.Failure = providerapi.OfficialFailure(item.Product, reason)
	case reason != "" || !verified:
		setUpdateFailure(item, "unverified", "unverified", "update_unverified")
	default:
		item.State, item.Reason, item.Guidance = "updated", "verified", "none"
	}
	return nil
}

func updateInterrupted(item *localipc.CLIUpdateItem, ctx context.Context, started bool) {
	state := "cancelled"
	if started {
		state = "unverified"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		setUpdateFailure(item, state, "deadline_exceeded", "update_timeout")
	} else {
		setUpdateFailure(item, state, "cancelled", "update_cancelled")
	}
}
