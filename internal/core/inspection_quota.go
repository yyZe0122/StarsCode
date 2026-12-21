package core

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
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
	authType     string
	owner        [32]byte
	changed      bool
	expires      time.Time
	report       localipc.OfficialQuotaReport
}

// A failed refresh withdraws the reusable reading. Keep only its identity
// while a desktop window can still be showing the previous sample.
func (q quotaEntry) identity() quotaEntry {
	return quotaEntry{installation: q.installation, scope: q.scope, authType: q.authType, owner: q.owner, changed: q.changed}
}

func (q quotaEntry) replacedBy(next quotaEntry) bool {
	return knownChange(q.installation, next.installation) || knownChange(q.scope, next.scope) || knownChange(q.authType, next.authType) ||
		q.owner != ([32]byte{}) && next.owner != ([32]byte{}) && q.owner != next.owner
}

func (c *Core) observeQuotaSourceLocked(id, revision, installation, scope string) {
	if c.inspectionRevision == revision && c.quotas[id].replacedBy(quotaEntry{installation: installation, scope: scope}) {
		c.quotas[id] = quotaEntry{changed: true}
	}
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
	c.inspectionRevision = revision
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

func (c *Core) OfficialQuotaRead(ctx context.Context, p localipc.OfficialQuotaReadParams) (localipc.OfficialQuotaReadResult, error) {
	return c.readQuota(ctx, p, (*inspection).queryQuota)
}

type quotaQuery func(*inspection, localipc.OfficialQuotaReadParams, providerconfig.InspectionTarget, quotaEntry) (quotaEntry, error)

func (c *Core) readQuota(ctx context.Context, p localipc.OfficialQuotaReadParams, query quotaQuery) (result localipc.OfficialQuotaReadResult, err error) {
	started := time.Now()
	var diag inspectionDiagnostic
	var i *inspection
	defer func() {
		diag.durationMS = new(time.Since(started).Milliseconds())
		c.finishInspection(ctx, i, diagnostics.OfficialQuotaRead, diag, err)
	}()
	if !driver.ValidMachineID(p.ProviderID) || p.ExpectedRevision == "" {
		return result, localipc.CommandError("protocol_error")
	}
	i, err = c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	if err != nil {
		return result, err
	}
	c.configMu.Lock()
	target, err := i.quotaTarget(p.ExpectedRevision)
	diag.provider = i.diagnosticProvider(err)
	if err != nil {
		c.configMu.Unlock()
		return result, err
	}
	old, cached := c.quotas[p.ProviderID]
	if cached {
		c.quotas[p.ProviderID] = old.identity()
	}
	generation := c.quotaGeneration
	if c.quotaQueries == nil {
		c.quotaQueries = make(map[string]context.CancelFunc)
	}
	c.quotaQueries[p.ProviderID] = i.cancel
	c.configMu.Unlock()

	entry, probeErr := query(i, p, target, old)
	c.configMu.Lock()
	defer c.configMu.Unlock()
	delete(c.quotaQueries, p.ProviderID)
	if generation != c.quotaGeneration {
		return result, localipc.CommandError("config_conflict")
	}
	_, checkErr := i.quotaTarget(p.ExpectedRevision)
	switch checkErr {
	case nil, localipc.CommandError("deadline_exceeded"), localipc.CommandError("cancelled"), errClosing:
	default:
		return result, checkErr
	}
	failure := knownFailure(probeErr)
	loginLost := errors.Is(probeErr, codex.ErrAccountChanged) || failure != nil && failure.Code == "not_authenticated"
	// An alias can disprove continuity while this query holds the old sample.
	// Do not republish that sample or feed its identity back to the alias.
	invalidated := !old.changed && c.quotas[p.ProviderID].changed
	if !invalidated && target.Official != nil && target.Official.AuthMode() == "local" && target.Official.Driver() == codex.ID {
		account := agentenv.Account{AuthType: entry.authType, Owner: entry.owner}
		if loginLost {
			account = agentenv.Account{State: "changed"}
		}
		c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, entry.scope, account)
	}
	if invalidated || checkErr != nil || probeErr != nil || !entry.report.Valid() {
		// A deadline can expire during shutdown or the second target check.
		// It must not hide a confirmed change from a caller retaining a sample.
		changed := loginLost || old.replacedBy(entry) || c.quotas[p.ProviderID].changed
		if changed && cached {
			c.quotas[p.ProviderID] = quotaEntry{changed: true}
		}
		if changed && (checkErr == nil || checkErr == localipc.CommandError("deadline_exceeded")) {
			return result, publicFailure("auth_required", probeErr)
		}
		if checkErr != nil {
			return result, checkErr
		}
		if probeErr != nil {
			return result, i.updateFailure(probeErr)
		}
		return result, localipc.CommandError("response_invalid")
	}
	result.OfficialQuotaRead = entry.report
	diag.result = diagnostics.Result(entry.report.State)
	if entry.installation != "" {
		if c.quotas == nil {
			c.quotas = make(map[string]quotaEntry)
		}
		if entry.owner == ([32]byte{}) {
			entry = entry.identity()
		}
		c.quotas[p.ProviderID] = entry
	}
	return result, nil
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
	entry.scope = launch.OfficialScope
	entry.installation = agentenv.ProgramID(r.Product, launch.Path, cmp.Or(launch.CodexVersion, launch.AntigravityVersion))
	if err := i.interrupted(); err != nil {
		return entry, err
	}
	if r.Product == codex.ID {
		var account agentenv.Account
		launch.DiscoveryAccount = &account
		limits, err := codex.ReadRateLimits(i.ctx, launch, func(owner [32]byte) bool {
			return !p.Refresh && old.owner == owner && old.authType == account.AuthType && old.scope == entry.scope &&
				old.installation == entry.installation && old.report.SavedRevision == p.ExpectedRevision && time.Now().Before(old.expires)
		})
		entry.authType, entry.owner = account.AuthType, account.Owner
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
	if errors.Is(err, codex.ErrAccountChanged) {
		// Preserve the observation through process cleanup, including joined failures.
		return errors.Join(localipc.CommandError("auth_required"), err)
	}
	if knownFailure(err) != nil {
		return err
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
