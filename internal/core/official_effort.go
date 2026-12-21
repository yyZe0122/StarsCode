package core

import (
	"maps"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// configMu protects the latest observation for each saved instance. Only
// these in-memory reports can authorize levels outside the offline range.
type officialModelReport struct {
	product, revision, installation, scope string
	account                                agentenv.Account
	expires                                time.Time
	levels                                 map[string][]string
}

func (r *officialModelReport) offers(revision, product, model, level string) bool {
	return r != nil && r.revision == revision && r.product == product &&
		time.Now().Before(r.expires) && slices.Contains(r.levels[model], level)
}

// The saved and task directories only advertise declared choices. An
// unlisted level can be selected from live discovery for an ordinary turn,
// without changing either directory or granting the task tool a new model.
func (c *Core) declaredEfforts(revision string, inst providerconfig.CatalogInstance, key string) []string {
	levels := inst.Efforts[key]
	if !providerconfig.OfficialEffortDriver(inst.Driver) || len(levels) == 0 {
		return levels
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	r := c.officialModels[inst.ID]
	return slices.DeleteFunc(slices.Clone(levels), func(level string) bool {
		return !providerconfig.OfflineOfficialEffort(inst.Driver, level) && !r.offers(revision, inst.Driver, key, level)
	})
}

func knownChange(a, b string) bool {
	return a != "" && a != "unknown" && b != "" && b != "unknown" && a != b
}

func (r *officialModelReport) accountChanged(a agentenv.Account) bool {
	old := r.account
	return a.State == "signed_out" || a.State == "changed" ||
		old.Owner != ([32]byte{}) && a.Owner != ([32]byte{}) && old.Owner != a.Owner ||
		knownChange(old.MaskedEmail, a.MaskedEmail) || knownChange(old.AuthType, a.AuthType) || knownChange(old.Plan, a.Plan)
}

// Use the login verified by this launch, even when its provider has never
// published a model list. Aliases share revocation, never model permissions.
func (c *Core) observeModelAccountLocked(product, revision, scope string, a agentenv.Account) {
	if scope == "" || a == (agentenv.Account{}) {
		return
	}
	// A verified login change also invalidates samples of aliases sharing it.
	if product == providerconfig.CodexDriver && revision == c.inspectionRevision {
		for id, q := range c.quotas {
			if q.scope == scope && (a.State == "signed_out" || a.State == "changed" ||
				q.replacedBy(quotaEntry{authType: a.AuthType, owner: a.Owner})) {
				c.quotas[id] = quotaEntry{changed: true}
			}
		}
	}
	sameLogin := func(_ string, r *officialModelReport) bool {
		return r.product == product && r.revision == revision && r.scope == scope
	}
	for id, r := range c.officialModels {
		if !sameLogin(id, r) {
			continue
		}
		if r.accountChanged(a) {
			// A sibling may have seen fewer identity fields. Its queued
			// permits also depend on the superseded login.
			maps.DeleteFunc(c.officialModels, sameLogin)
			return
		}
		r.observeAccount(a)
	}
}

func (r *officialModelReport) observeAccount(a agentenv.Account) {
	if a.Owner != ([32]byte{}) {
		r.account.Owner = a.Owner
	}
	if a.MaskedEmail != "" {
		r.account.MaskedEmail = a.MaskedEmail
	}
	if a.AuthType != "" && a.AuthType != "unknown" {
		r.account.AuthType = a.AuthType
	}
	if a.Plan != "" && a.Plan != "unknown" {
		r.account.Plan = a.Plan
	}
}

func (c *Core) publishModelReportLocked(report localipc.OfficialModelsDiscoverReport, source *officialModelReport) {
	id := report.ProviderID
	if id == "" || !providerconfig.OfficialEffortDriver(report.Product) {
		return
	}
	if report.State == "signed_out" || report.Failure != nil && report.Failure.Code == "not_authenticated" {
		source.account.State = "signed_out"
	}
	// Account evidence can precede an empty list or a failed model query.
	c.observeQuotaSourceLocked(id, report.ExpectedRevision, report.InstallationID, source.scope)
	c.observeModelAccountLocked(report.Product, report.ExpectedRevision, source.scope, source.account)
	if report.State != "ok" || source.scope == "" || source.account.State == "signed_out" || source.account.State == "changed" {
		delete(c.officialModels, id)
		return
	}
	source.product, source.revision, source.installation = report.Product, report.ExpectedRevision, report.InstallationID
	source.expires = time.Now().Add(5 * time.Minute)
	source.levels = make(map[string][]string, len(report.Models))
	for _, m := range report.Models {
		source.levels[m.ID] = slices.Clone(m.Efforts)
	}
	// An unchanged successful refresh extends a queued selection. A
	// removed option, even if later advertised again, cannot revive it.
	if old := c.officialModels[id]; old != nil && old.revision == source.revision && old.product == source.product &&
		old.scope == source.scope && old.installation == source.installation && time.Now().Before(old.expires) {
		if maps.EqualFunc(old.levels, source.levels, slices.Equal[[]string]) {
			old.expires = source.expires
			return
		}
		source.account = old.account
	}
	if c.officialModels == nil {
		c.officialModels = make(map[string]*officialModelReport)
	}
	c.officialModels[id] = source
}

// Bind the final effective level, after candidate selection, inheritance or
// replay of a frozen binding. Only ordinary explicit overrides need a saved
// allowlist for an offline level. A manual value is never discovery evidence.
func (c *Core) bindOfficialEffort(snapshot *providerconfig.Snapshot, b *driverBinding, override *string, explicit bool) error {
	s := b.selection
	if !providerconfig.OfficialEffortDriver(s.Driver) {
		return nil
	}
	level := b.effort
	if override != nil {
		level = *override
	}
	if level == "" && !explicit {
		return nil
	}
	if !providerconfig.ValidEffortToken(level) || snapshot.ContainsCredential(level) || sensitiveInputFormat.MatchString(level) || sensitiveCredentialLiteral(level) {
		return driver.InvalidSelection
	}
	if providerconfig.OfflineOfficialEffort(s.Driver, level) && (!explicit || slices.Contains(snapshot.SupportedEfforts(s.Model), level)) {
		return nil
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	r := c.officialModels[s.Provider]
	if r != nil && r.revision == snapshot.SavedRevision && r.scope != string(b.scope) {
		delete(c.officialModels, s.Provider)
		return driver.InvalidSelection
	}
	if b.address != "local" || !r.offers(snapshot.SavedRevision, s.Driver, b.modelID, level) {
		return driver.InvalidSelection
	}
	b.effortPermit = &agentenv.EffortPermit{Product: s.Driver, Model: b.modelID, Level: level,
		Verify: func(installation, scope string, a agentenv.Account) bool {
			c.configMu.Lock()
			defer c.configMu.Unlock()
			if c.life.Err() != nil || c.officialModels[s.Provider] != r || !time.Now().Before(r.expires) {
				return false
			}
			if installation != "" && (installation != r.installation || scope != r.scope) {
				delete(c.officialModels, s.Provider)
				return false
			}
			c.observeModelAccountLocked(r.product, r.revision, r.scope, a)
			return c.officialModels[s.Provider] == r
		},
	}
	return nil
}
