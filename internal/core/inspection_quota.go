package core

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// configMu protects publication and invalidation, including a change away
// from, then back to, the original saved revision during a request.
type quotaEntry struct {
	installation string
	scope        string
	owner        [32]byte
	expires      time.Time
	report       localipc.OfficialQuotaReport
}

// Quotas and official model reports share the same saved installation
// and configuration generation. Neither may survive a replacement.
func (c *Core) invalidateQuotasLocked() {
	c.quotaGeneration++
	c.inspectionRevision = ""
	clear(c.officialModels)
	clear(c.quotas)
	for _, cancel := range c.quotaQueries {
		cancel()
	}
}

func (i *inspection) quotaTarget(revision string) (providerconfig.InspectionTarget, error) {
	var empty providerconfig.InspectionTarget
	if err := i.interrupted(); err != nil {
		return empty, err
	}
	c := i.core
	in, err := c.readConfigInputs()
	if err != nil {
		return empty, configFailure(err)
	}
	if in.Revision(c.configKey[:]) != revision {
		return empty, localipc.CommandError("config_conflict")
	}
	target, err := in.OfficialInspectionTarget(i.providerID)
	switch {
	case errors.Is(err, driver.UnknownProvider):
		return empty, localipc.CommandError("unknown_provider")
	case errors.Is(err, providerconfig.ErrInstanceDisabled), err == nil && !target.UsageAccess:
		// The saved file can also revoke access outside ConfigApply.
		delete(c.quotas, i.providerID)
		return empty, localipc.CommandError("forbidden")
	case err != nil:
		return empty, configFailure(err)
	}
	return target, i.interrupted()
}

func (c *Core) OfficialQuotaRead(ctx context.Context, p localipc.OfficialQuotaReadParams) (result localipc.OfficialQuotaReadResult, err error) {
	if !driver.ValidMachineID(p.ProviderID) || p.ExpectedRevision == "" {
		return result, localipc.CommandError("protocol_error")
	}
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	if err != nil {
		return result, err
	}
	defer i.end()
	c.configMu.Lock()
	target, err := i.quotaTarget(p.ExpectedRevision)
	if err != nil {
		c.configMu.Unlock()
		return result, err
	}
	old := c.quotas[p.ProviderID]
	delete(c.quotas, p.ProviderID)
	generation := c.quotaGeneration
	if c.quotaQueries == nil {
		c.quotaQueries = make(map[string]context.CancelFunc)
	}
	c.quotaQueries[p.ProviderID] = i.cancel
	c.configMu.Unlock()

	entry, probeErr := i.queryQuota(p, target, old)
	c.configMu.Lock()
	defer c.configMu.Unlock()
	delete(c.quotaQueries, p.ProviderID)
	if generation != c.quotaGeneration {
		return result, localipc.CommandError("config_conflict")
	}
	if _, err := i.quotaTarget(p.ExpectedRevision); err != nil {
		return result, err
	}
	if target.Official != nil && target.Official.AuthMode() == "local" && target.Official.Driver() == codex.ID {
		if failure := knownFailure(probeErr); errors.Is(probeErr, codex.ErrAccountChanged) || failure != nil && failure.Code == "not_authenticated" {
			c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, entry.scope, agentenv.Account{State: "changed"})
		} else if entry.owner != ([32]byte{}) {
			c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, entry.scope, agentenv.Account{Owner: entry.owner})
		}
	}
	if probeErr != nil {
		return result, i.updateFailure(probeErr)
	}
	if !entry.report.Valid() {
		return result, localipc.CommandError("response_invalid")
	}
	if entry.owner != ([32]byte{}) {
		if c.quotas == nil {
			c.quotas = make(map[string]quotaEntry)
		}
		c.quotas[p.ProviderID] = entry
	}
	return localipc.OfficialQuotaReadResult{OfficialQuotaRead: entry.report}, nil
}

func (i *inspection) queryQuota(p localipc.OfficialQuotaReadParams, target providerconfig.InspectionTarget, old quotaEntry) (quotaEntry, error) {
	entry := quotaEntry{}
	r := &entry.report
	r.InspectionSource = i.providerSource(p.ExpectedRevision)
	r.State, r.Product, r.Groups = "unsupported", "http", []localipc.QuotaGroup{}
	if target.Official == nil {
		return entry, nil
	}
	instance := *target.Official
	r.Product = instance.Driver()
	if r.Product != codex.ID && r.Product != providerconfig.AntigravityDriver {
		return entry, nil
	}
	launch, cleanup, err := agentenv.PrepareAccount(i.ctx, instance, i.core.configDir, i.core.inspectionWorkspaces())
	if err != nil {
		return entry, err
	}
	defer cleanup()
	if err := i.interrupted(); err != nil {
		return entry, err
	}
	if r.Product == codex.ID {
		entry.scope = launch.OfficialScope
		entry.installation = agentenv.InstallationKey(launch.Path) + ":" + launch.CodexVersion
		limits, err := codex.ReadRateLimits(i.ctx, launch, func(owner [32]byte) bool {
			entry.owner = owner
			return !p.Refresh && old.owner == owner && old.scope == entry.scope && old.installation == entry.installation &&
				old.report.SavedRevision == p.ExpectedRevision && time.Now().Before(old.expires)
		})
		if err != nil {
			return entry, quotaFailure(err)
		}
		if limits.RateLimits == nil {
			return old, nil
		}
		r.Groups = codexGroups(limits)
	} else {
		usage, err := antigravity.ReadUsage(i.ctx, launch)
		if err != nil {
			return entry, quotaFailure(err)
		}
		for _, group := range usage.Groups {
			g := localipc.QuotaGroup{GroupName: group.Name, Buckets: []localipc.QuotaBucket{}}
			for _, bucket := range group.Buckets {
				b := localipc.QuotaBucket{BucketID: bucket.ID, Label: bucket.Name, Window: bucket.Window, RemainingPercent: bucket.RemainingPercent}
				if bucket.ResetTime != nil {
					b.ResetTime = new(bucket.ResetTime.UTC().Format(time.RFC3339Nano))
				}
				g.Buckets = append(g.Buckets, b)
			}
			r.Groups = append(r.Groups, g)
		}
	}
	r.State, r.CheckedAt = "ok", providerCheckedAt()
	entry.expires = time.Now().Add(time.Minute)
	for _, g := range r.Groups {
		for _, b := range g.Buckets {
			if b.ResetsAt != nil {
				if at, err := time.Parse(time.RFC3339Nano, *b.ResetsAt); err == nil && at.Before(entry.expires) {
					entry.expires = at
				}
			}
		}
	}
	return entry, nil
}

func quotaFailure(err error) error {
	if knownFailure(err) != nil {
		return err
	}
	if errors.Is(err, codex.ErrAccountChanged) {
		// Preserve the internal reason until the cache has been withdrawn.
		return errors.Join(localipc.CommandError("remote_unavailable"), codex.ErrAccountChanged)
	}
	return localipc.CommandError("remote_unavailable")
}

func codexGroups(limits codex.AccountRateLimits) []localipc.QuotaGroup {
	groups := []localipc.QuotaGroup{}
	add := func(s codex.RateLimitSnapshot) {
		id := cmp.Or(s.LimitID, "codex")
		g := localipc.QuotaGroup{GroupName: cmp.Or(s.LimitName, id), Buckets: []localipc.QuotaBucket{}}
		for _, v := range []struct {
			name string
			w    *codex.RateLimitWindow
		}{{"primary", s.Primary}, {"secondary", s.Secondary}} {
			w := v.w
			if w == nil {
				continue
			}
			b := localipc.QuotaBucket{BucketID: id, Label: g.GroupName, Window: v.name, RemainingPercent: w.RemainingPercent}
			if n := w.WindowDurationMins; n != nil && *n > 0 && *n <= 2147483647 {
				b.WindowDurationMins = *n
			}
			if n := w.ResetsAt; n != nil && *n > 0 && *n <= 253402300799 {
				b.ResetsAt = new(time.Unix(*n, 0).UTC().Format(time.RFC3339))
			}
			g.Buckets = append(g.Buckets, b)
		}
		if len(g.Buckets) > 0 {
			groups = append(groups, g)
		}
	}
	add(*limits.RateLimits)
	for _, id := range slices.Sorted(maps.Keys(limits.RateLimitsByLimitID)) {
		if id != cmp.Or(limits.RateLimits.LimitID, "codex") {
			add(limits.RateLimitsByLimitID[id])
		}
	}
	return groups
}
