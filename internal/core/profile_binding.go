package core

import (
	"cmp"
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Only new nodes consult the effective definition across all three scopes.
func (c *Core) resolveProfile(ctx context.Context, workspace string, ref driver.ProfileRef) (agentprofile.ProfileV1, error) {
	store, err := c.profileStore(ctx, workspace, "", false)
	if err != nil {
		return agentprofile.ProfileV1{}, err
	}
	p, err := store.Resolve(ref)
	return p, profileFailure(err)
}

func (c *Core) frozenProfile(record profileRecord) (agentprofile.ProfileV1, error) {
	p, err := c.frozenProfiles.Read(record.Ref)
	if err != nil || recordProfile(record.Ref, p) != record {
		return agentprofile.ProfileV1{}, errStorage
	}
	return p, nil
}

// Resolve each node independently. The profile is also shared by the
// frozen snapshot and must retain its original binding and revision.
func profileModel(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parentModel, override string) string {
	if p.Binding.Slot != agentprofile.DefaultSlot {
		return p.Binding.Model
	}
	if override != "" {
		return override
	}
	if p.Kind == agentprofile.Planet {
		return snapshot.TaskModel(parentModel, p.Role)
	}
	return snapshot.Main
}

// A manual model replaces the template's candidate list, never its policy.
func explicitProfileSelection(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, ref string) (driver.Selection, error) {
	id, err := snapshot.ModelDriver(ref)
	if err != nil {
		return driver.Selection{}, err
	}
	provider, _, _ := driver.SplitModelRef(ref)
	return driver.Selection{Driver: id, Provider: provider, Model: ref, Role: p.Role, RequestedMode: p.Mode}, nil
}

func supportsNativeEffort(protocol string) bool {
	return protocol == providerconfig.ProtocolOpenAIChat || protocol == providerconfig.ProtocolOpenAIResponses
}

const errCandidatesExhausted = localipc.CommandError("profile_candidates_exhausted")

// Keep authorization independent of which candidate happens to be available.
// The IPC server sets the restrictions from the negotiated capabilities.
type profileAccess struct {
	noCandidates  bool
	noAntigravity bool
}

func turnProfileAccess(p localipc.StartTurnParams) profileAccess {
	return profileAccess{noCandidates: p.NoProfileCandidates, noAntigravity: p.NoAntigravity}
}

func (a profileAccess) check(p agentprofile.ProfileV1) error {
	return localipc.CheckProfileAccess(p, a.noCandidates, a.noAntigravity)
}

// A cursor belongs to one first admission. Only its public model identifiers
// and fixed reason codes are frozen. The wire ID used for alias deduplication
// stays local to the cursor.
type profileCandidates struct {
	snapshot *providerconfig.Snapshot
	template agentprofile.ProfileV1
	items    []agentprofile.Binding
	source   string
	intent   string // workflow only, applied independently to each candidate
	seen     map[candidateKey]int
	steps    []candidateStep
}

func (q *profileCandidates) count() int {
	if q == nil {
		return 0
	}
	return len(q.items)
}

// A missing catalog key does not denote a wire model. In particular it
// cannot suppress a later alias whose valid wire ID happens to match it.
type candidateKey struct {
	driver, provider, model, effort string
	unresolved                      bool
}

func newProfileCandidates(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parentModel, override string) (*profileCandidates, error) {
	if !snapshot.HasRole(p.Role) {
		return nil, driver.UnknownRole
	}
	if override != "" && p.Binding.Slot != agentprofile.DefaultSlot {
		return nil, driver.BindingMismatch
	}
	q := &profileCandidates{snapshot: snapshot, template: p, source: "profile", items: p.Bindings(), seen: make(map[candidateKey]int)}
	if p.Binding.Slot == agentprofile.DefaultSlot {
		model := profileModel(snapshot, p, parentModel, override)
		id, err := snapshot.ModelDriver(model)
		if err != nil {
			return nil, err
		}
		if override != "" {
			// Automatic selection visits the sorted snapshot directory. Avoid
			// rebuilding the entire catalog for each model on every graph node.
			_, listed := slices.BinarySearchFunc(snapshot.Models, model, func(m providerconfig.ModelRef, ref string) int {
				return cmp.Compare(m.ID, ref)
			})
			if !listed && !workflowModelAvailable(snapshot.Catalog(), model) {
				return nil, driver.UnknownModel
			}
		}
		q.source, q.items[0] = "default", agentprofile.Binding{Driver: id, Model: model}
	}
	return q, nil
}

func (c *Core) firstProfileCandidate(snapshot *providerconfig.Snapshot, workspace string, p agentprofile.ProfileV1, parentModel, override, intent string) (*profileCandidate, *profileCandidates, error) {
	q, err := newProfileCandidates(snapshot, p, parentModel, override)
	if err != nil {
		return nil, nil, err
	}
	q.intent = intent
	pick, err := q.next(c, workspace, nil)
	return pick, q, err
}

func (p *profileCandidate) selection(template agentprofile.ProfileV1) driver.Selection {
	step := p.selected()
	provider, _, _ := driver.SplitModelRef(step.Model)
	return driver.Selection{Driver: step.Driver, Provider: provider, Model: step.Model, Role: template.Role, RequestedMode: template.Mode}
}

// Only this local resolution pass can skip a candidate. Any failure from
// the subsequent root or child admission is terminal. No Engine or program
// is opened, including inside the missing-default-credential snapshot check.
func (q *profileCandidates) next(c *Core, workspace string, rejected error) (*profileCandidate, error) {
	if rejected != nil && len(q.steps) == 0 {
		return nil, driver.InvalidSelection
	}
	if len(q.steps) != 0 {
		last := &q.steps[len(q.steps)-1]
		reason := driver.CandidateRejectionReason(rejected)
		if last.Reason != "selected" || last.Driver != driver.NativeID || reason == "" {
			return nil, driver.InvalidSelection
		}
		last.Reason = reason
	}
	// Preserve the existing error codes for declarations without the
	// extension. A lone explicit effort still uses candidate admission.
	ordered := len(q.items) > 1 || q.template.Binding.Effort != ""
	for len(q.steps) < len(q.items) {
		b := q.items[len(q.steps)]
		step := candidateStep{Driver: b.Driver, Model: b.Model, Effort: b.Effort}
		key, err := c.resolveCandidate(q.snapshot, workspace, &step, ordered)
		if err != nil {
			return nil, err
		}
		if !step.safe(q.snapshot) {
			return nil, driver.InvalidSelection
		}
		if step.Reason != "" {
			// Even a missing instance cannot turn an ineligible driver
			// into a way around the template's own restrictions.
			adapter, _ := c.drivers.lookup(step.Driver)
			p := workflowExecutionProfile(q.template, q.intent, adapter.caps.Workflow)
			if p.Kind == agentprofile.Planet && !adapter.caps.CanRunPlanet() ||
				p.Worktree == agentprofile.Isolated && adapter.kind != nativeDriver {
				return nil, driver.PermissionUnsupported
			}
			// Check mode and bridge support without manufacturing an
			// instance or an effective tool set for the missing model.
			probe := driver.Selection{RequestedMode: p.Mode, Role: p.Role}
			if _, err := probe.Admit(adapter.caps, driver.Admission{Ancestor: p.Permissions(), ApprovalBridge: c.bindInteractions != nil}); err != nil {
				return nil, err
			}
		}
		if prior := q.seen[key]; prior != 0 {
			step.Reason, step.DuplicateOf = "duplicate", prior
		} else {
			q.seen[key] = len(q.steps) + 1
		}
		if step.Reason == "" {
			step.Reason = "selected"
			q.steps = append(q.steps, step)
			return &profileCandidate{Source: q.source, Steps: slices.Clone(q.steps)}, nil
		}
		q.steps = append(q.steps, step)
	}
	return nil, errCandidatesExhausted
}

func (s candidateStep) safe(snapshot *providerconfig.Snapshot) bool {
	return s.valid() && !snapshot.ContainsCredential(s.Model) && !snapshot.ContainsCredential(s.Effort)
}

func (c *Core) resolveCandidate(snapshot *providerconfig.Snapshot, workspace string, step *candidateStep, ordered bool) (candidateKey, error) {
	provider, model, ok := driver.SplitModelRef(step.Model)
	key := candidateKey{driver: step.Driver, provider: provider, model: model, effort: step.Effort}
	if !ok || !validDriverModelID(step.Driver, model) {
		return key, driver.InvalidSelection
	}
	if _, known := c.drivers.lookup(step.Driver); !known {
		return key, driver.UnknownDriver
	}
	id, err := snapshot.ModelDriver(step.Model)
	if err == driver.UnknownProvider && ordered {
		step.Reason = "instance_missing"
		key.unresolved = true
		return key, nil
	}
	if err != nil {
		return key, err
	}
	if id != step.Driver {
		return key, driver.BindingMismatch
	}
	if id == driver.NativeID {
		m, err := snapshot.NativeCandidate(step.Model)
		if err != nil && err != driver.UnknownModel && err != providerconfig.ErrCredentialMissing {
			return key, err
		}
		if _, _, routeErr := nativeConnection(&m); routeErr != nil {
			return key, routeErr
		}
		if step.Effort != "" && !supportsNativeEffort(m.Protocol) {
			return key, driver.BindingMismatch
		}
		step.Effort, key.model = cmp.Or(step.Effort, m.ReasoningEffort), m.ModelID
		switch err {
		case driver.UnknownModel:
			if !ordered {
				return key, err
			}
			step.Reason = "model_missing"
			key.unresolved = true
		case providerconfig.ErrCredentialMissing:
			if !ordered {
				_, cause := snapshot.Resolve(step.Model)
				return key, cause
			}
			step.Reason = "credential_missing"
		}
	} else {
		instance, err := snapshot.OfficialInstance(id, provider)
		if err != nil {
			return key, err
		}
		step.Effort = cmp.Or(step.Effort, instance.ModelEffort(model))
		if ordered {
			probe, err := agentenv.ProbeExecutable(c.life, instance, c.configDir, append(c.inspectionWorkspaces(), workspace))
			if err != nil {
				return key, err
			}
			switch probe.Reason {
			case "executable_missing":
				step.Reason = "executable_missing"
			case "":
			default:
				return key, providerconfig.ConfigError
			}
		}
	}
	key.effort = step.Effort
	return key, nil
}

// A manual handoff or a one-turn default-slot amendment has no template
// candidate ordinal. Freeze the target model preference independently.
func (b driverBinding) manualCandidate(snapshot *providerconfig.Snapshot, source string) (*profileCandidate, error) {
	step := candidateStep{Driver: b.selection.Driver, Model: b.selection.Model, Effort: b.effort, Reason: "selected"}
	if !step.safe(snapshot) {
		return nil, driver.InvalidSelection
	}
	return &profileCandidate{Source: source, Steps: []candidateStep{step}}, nil
}

func (c *Core) resolveProfileRules(lang promptlang.Language, workspace string, selected driver.Selection, kind driverKind, ref driver.ProfileRef, prompt string) (driver.RuleBundle, error) {
	var profile *driver.ProfileRef
	if ref != (driver.ProfileRef{}) {
		profile = &ref
	}
	rules, err := providerconfig.ResolveRulesFor(lang, c.configDir, workspace, selected, profile, prompt, c.recordScan)
	if err != nil {
		if profile != nil {
			// Parser details can include names taken from the frozen prompt.
			return driver.RuleBundle{}, driver.RulesError
		}
		return driver.RuleBundle{}, err
	}
	if kind == officialDriver && rules.Text == "" {
		summary := rules.Summary()
		summary.Delivery.State = driver.RulesEmpty
		rules = driver.NewRuleBundle("", summary)
	}
	return rules, nil
}
