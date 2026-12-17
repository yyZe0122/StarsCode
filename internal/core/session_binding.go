package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	errBindingMissing    = localipc.CommandError("session_binding_missing")
	errConnectionChanged = localipc.CommandError("session_connection_changed")
)

// Private admission evidence. AuthFields identifies occupied credential
// slots, never their values. A key rotation keeps the same binding.
type sessionBinding struct {
	Identity       string            `json:"identity_sha256"`
	AuthFields     string            `json:"auth_fields_sha256,omitempty"`
	ConfigEffects  driver.Permission `json:"config_effects,omitempty"`
	Compact        compactBinding    `json:"compact,omitzero"`
	Drawing        drawingBinding    `json:"drawing,omitzero"`
	Candidate      *profileCandidate `json:"candidate,omitempty"`
	Effort         *string           `json:"effort,omitempty"`      // ordinary child only, including frozen omission
	TurnEffort     string            `json:"turn_effort,omitempty"` // effective ordinary root value for this admission only
	ExplicitEffort bool              `json:"explicit_effort,omitempty"`
	PermissionMode string            `json:"permission_mode,omitempty"` // official invocation only, never part of connection identity
	ACPModeSHA256  string            `json:"acp_mode_sha256,omitempty"` // native selector, not a host permission
	HostTools      driver.HostTools  `json:"host_tools,omitzero"`
}

func (b sessionBinding) same(other sessionBinding) bool {
	// Each invocation negotiates its own authority within the frozen ceiling.
	b.Drawing.Active, other.Drawing.Active = false, false
	b.TurnEffort, other.TurnEffort = "", ""
	b.ExplicitEffort, other.ExplicitEffort = false, false
	b.PermissionMode, other.PermissionMode = "", ""
	b.ACPModeSHA256, other.ACPModeSHA256 = "", ""
	p, q := b.Candidate, other.Candidate
	left, right := b.Effort, other.Effort
	b.Candidate, other.Candidate, b.Effort, other.Effort = nil, nil, nil, nil
	return b == other && p.equal(q) && (left == right || left != nil && right != nil && *left == *right)
}

func (b sessionBinding) honorsApproval(selected driver.Selection) bool {
	if selected.Driver == driver.NativeID {
		return selected.Permission&driver.MutatingEffects == 0
	}
	return b.PermissionMode == "approval"
}

func (b sessionBinding) childEffort() *string {
	if b.Effort != nil {
		return new(*b.Effort)
	}
	return b.Candidate.effort()
}

func newHostTools(adapter driverAdapter, selected driver.Selection, workflow bool) driver.HostTools {
	if adapter.kind != officialDriver || !adapter.caps.HostTasks || selected.Permission&driver.Task == 0 {
		return driver.HostTools{}
	}
	return driver.HostTools{TaskRegistered: true, ListModelsRegistered: !workflow}
}

func (b sessionBinding) registeredTools(selected driver.Selection) driver.HostTools {
	tools := b.HostTools
	// Before host_tools, Task on a committed official UUID already meant
	// the task tool was registered. It proves no other registration.
	if selected.Driver != v2ACPDriver && publishedV2DriverRules[selected.Driver].official && selected.Permission&driver.Task != 0 {
		tools.TaskRegistered = true
	}
	return tools
}

func (b *sessionBinding) UnmarshalJSON(raw []byte) error {
	var fields, mode *string
	if err := decodeRecordFields(raw, map[string]any{"identity_sha256": &b.Identity}, map[string]any{
		"auth_fields_sha256": &fields, "config_effects": &b.ConfigEffects, "compact": &b.Compact, "candidate": &b.Candidate,
		"turn_effort": &b.TurnEffort, "explicit_effort": &b.ExplicitEffort,
		"permission_mode": &b.PermissionMode, "acp_mode_sha256": &mode,
		"effort": &b.Effort, "host_tools": &b.HostTools, "drawing": &b.Drawing,
	}); err != nil {
		return err
	}
	if !ruleHashPattern.MatchString(b.Identity) || fields != nil && !ruleHashPattern.MatchString(*fields) ||
		mode != nil && !ruleHashPattern.MatchString(*mode) {
		return errors.New("invalid session binding")
	}
	if fields != nil {
		b.AuthFields = *fields
	}
	if mode != nil {
		b.ACPModeSHA256 = *mode
	}
	return nil
}

// Only root starts carry the tree-wide configuration ceiling. The
// per-call permission can be smaller, including zero in plan mode.
func (b sessionBinding) validateAdmission(selected driver.Selection, root bool) error {
	if b.ACPModeSHA256 != "" && (selected.Driver != v2ACPDriver || !ruleHashPattern.MatchString(b.ACPModeSHA256)) {
		return driver.BindingMismatch
	}
	if b.PermissionMode != "" && (b.Identity == "" || !publishedV2DriverRules[selected.Driver].official ||
		b.PermissionMode != "full" && b.PermissionMode != "approval") {
		return driver.BindingMismatch
	}
	if err := b.checkDrawing(selected, root); err != nil {
		return err
	}
	if b.ExplicitEffort && b.TurnEffort == "" || b.TurnEffort != "" && (!root || b.Identity == "" || b.Candidate != nil ||
		!(candidateStep{Driver: selected.Driver, Model: selected.Model, Effort: b.TurnEffort}).validTurnEffort()) {
		return driver.BindingMismatch
	}
	if b.Effort != nil && (root || b.Identity == "" || b.Candidate != nil ||
		!(candidateStep{Driver: selected.Driver, Model: selected.Model, Effort: *b.Effort}).validTaskTarget()) {
		return driver.BindingMismatch
	}
	if b.HostTools != (driver.HostTools{}) {
		rule := publishedV2DriverRules[selected.Driver]
		spec := driver.TurnSpec{Selection: selected, HostTools: b.HostTools, Child: !root}
		if b.Identity == "" || spec.CheckHostTools() != nil ||
			b.HostTools.RecallRegistered && (!rule.contextRecall || b.Candidate != nil) ||
			selected.Driver != driver.NativeID && (!rule.official || !rule.hostTasks) {
			return driver.BindingMismatch
		}
	}
	if b.Identity == "" {
		return nil // A historical admission without binding evidence is read-only.
	}
	if root {
		const always = driver.FileWrite | driver.Shell
		if b.ConfigEffects&always != always || b.ConfigEffects&^driver.AllEffects != 0 || selected.Permission&^b.ConfigEffects != 0 {
			return errors.New("invalid root configuration permissions")
		}
	} else if b.ConfigEffects != 0 {
		return errors.New("unexpected child configuration permissions")
	}
	if (selected.Driver == driver.NativeID) != (b.Compact.Model != "") ||
		b.Compact.Model == selected.Model && (b.Compact.Identity != b.Identity || b.Compact.AuthFields != b.AuthFields) {
		return errors.New("invalid session summary binding")
	}
	return nil
}

func bindingHash(fields ...string) string {
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (b driverBinding) evidence() sessionBinding {
	s := b.selection
	// Official scope already covers the verified login namespace, Codex
	// provider and URL or Kimi region. No supported login exposes a verified
	// stable account ID here. Never inspect a token to synthesize one.
	return sessionBinding{
		Identity:   bindingHash(s.Driver, s.Provider, b.protocol, b.address, b.modelID, string(b.scope)),
		AuthFields: b.authFields,
	}
}

// Mirror providerhttp.Endpoint and the four protocol defaults. Base URLs
// cannot contain userinfo or a query. Keep routing parameters in the path
// identity, but omit known authentication query values and all header values.
func nativeConnection(m *providerconfig.Resolved) (string, string, error) {
	base, err := url.Parse(m.BaseURL)
	if err != nil || base.Host == "" || base.Scheme != "http" && base.Scheme != "https" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", "", driver.ModelUnavailable
	}
	path := m.CompletionPath
	if path == "" {
		switch m.Protocol {
		case providerconfig.ProtocolOpenAIChat:
			path = "/v1/chat/completions"
		case providerconfig.ProtocolOpenAIResponses:
			path = "/v1/responses"
		case providerconfig.ProtocolAnthropicMessages:
			path = "/v1/messages"
		case providerconfig.ProtocolGeminiGenerate:
			path = "/v1beta/models/{model}:generateContent"
		}
	}
	if m.Protocol == providerconfig.ProtocolGeminiGenerate {
		path = strings.ReplaceAll(path, "{model}", url.PathEscape(m.ModelID))
	}
	ref, err := url.Parse(path)
	if err != nil || ref.IsAbs() || ref.Host != "" || ref.Fragment != "" || !strings.HasPrefix(ref.Path, "/") {
		return "", "", driver.ModelUnavailable
	}
	base.Host = strings.ToLower(base.Host)
	base.Path = strings.TrimRight(base.Path, "/")
	if strings.HasSuffix(base.Path, "/v1") && strings.HasPrefix(ref.Path, "/v1/") {
		ref.Path = strings.TrimPrefix(ref.Path, "/v1")
	}
	base.Path += ref.Path
	base.RawPath = ""
	var auth []string
	base.RawQuery, auth = m.ConnectionAuth(ref.RawQuery)
	var fields string
	if len(auth) != 0 {
		slices.Sort(auth)
		fields = bindingHash(auth...)
	}
	return base.String(), fields, nil
}

func (b sessionBinding) check(current sessionBinding) error {
	switch {
	case b.Identity == "":
		return errBindingMissing
	case b.Identity != current.Identity:
		return errConnectionChanged
	case b.AuthFields != current.AuthFields:
		return localipc.CommandError("credential_unavailable")
	}
	return nil
}

func (s *treeState) rootEvidence() sessionBinding {
	return s.rootBackends[identityOf(s.selection)].binding
}

func (c *Core) acquireBoundSnapshot(s *treeState, params localipc.StartTurnParams, wf *workflowTurn, handoff bool) (*providerconfig.Snapshot, error) {
	snapshot, err := c.acquireTurnSnapshot(true, func(snapshot *providerconfig.Snapshot) error {
		// An unused default may lack credentials. Neither an explicit
		// change nor a decision makes the original connection optional.
		if params.ProfileRef != nil && *params.ProfileRef != s.rootProfile.Ref {
			return selectionFailure(driver.BindingMismatch)
		}
		if err := checkBoundDriver(snapshot, s.selection); err != nil {
			return err
		}
		if err := checkLocalModel(snapshot, s.selection); err != nil {
			if errors.Is(err, localipc.CommandError(driver.UnknownProvider)) || errors.Is(err, localipc.CommandError(driver.UnknownModel)) {
				return errConnectionChanged
			}
			return err
		}
		base := rootCandidate{selection: s.selection, profile: s.rootProfile}
		if wf != nil {
			base.selection = wf.rootSelection(s, s.selection)
		}
		if err := c.checkRootModel(snapshot, params, base, handoff); err != nil {
			return err
		}
		if wf != nil && wf.control != nil && wf.control.Model != "" && wf.control.NodeID != s.workflow.Graph.StarID() {
			model := wf.control.Model
			id, err := snapshot.ModelDriver(model)
			if err != nil {
				return selectionFailure(err)
			}
			if !workflowModelAvailable(snapshot.Catalog(), model) {
				return selectionFailure(driver.UnknownModel)
			}
			return checkLocalModel(snapshot, driver.Selection{Driver: id, Model: model})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := c.verifyRoot(snapshot, s); err != nil {
		c.releaseSnapshot(snapshot)
		return nil, err
	}
	return snapshot, nil
}

// Only configuration-backed drivers require a declared provider.
func checkBoundDriver(snapshot *providerconfig.Snapshot, selected driver.Selection) error {
	switch selected.Driver {
	case driver.NativeID, providerconfig.CodexDriver, providerconfig.ClaudeDriver, providerconfig.ACPDriver, providerconfig.AntigravityDriver:
		if id, err := snapshot.ModelDriver(selected.Model); errors.Is(err, providerconfig.ErrInstanceDisabled) {
			return selectionFailure(err)
		} else if err != nil || id != selected.Driver {
			return errConnectionChanged
		}
	}
	return nil
}

// Verify the source independently of any requested target. No session is
// opened, resumed or given history by the preparation functions.
func (c *Core) verifyConnection(snapshot *providerconfig.Snapshot, selected driver.Selection, prior sessionBinding) error {
	if prior.Identity == "" {
		return errBindingMissing
	}
	adapter, ok := c.drivers.lookup(selected.Driver)
	if !ok {
		return selectionFailure(driver.UnknownDriver)
	}
	if err := checkBoundDriver(snapshot, selected); err != nil {
		return err
	}
	current, err := adapter.prepare(c, snapshot, selected)
	if errors.Is(err, driver.UnknownModel) || errors.Is(err, driver.UnknownProvider) {
		return errConnectionChanged
	}
	if err != nil {
		return bindingFailure(err)
	}
	return prior.check(current.evidence())
}

// A task may persist the error as a tool result. Keep the public code
// without local paths, credential references or inspection details.
func bindingFailure(err error) error {
	if code, ok := errors.AsType[localipc.CommandError](selectionFailure(err)); ok {
		return publicFailure(code, err)
	}
	return publicFailure("engine_error", err)
}

func (c *Core) verifyRoot(snapshot *providerconfig.Snapshot, s *treeState) error {
	if err := c.verifySession(snapshot, s.selection, s.rootEvidence()); err != nil {
		return err
	}
	if s.workflow == nil {
		if target := s.rootEvidence().Drawing.Dedicated; target.Model != "" {
			if err := c.verifyCompact(snapshot, target); err != nil {
				return err
			}
			if _, err := c.drawingModel(snapshot, target.Model); err != nil {
				return bindingFailure(err)
			}
		}
		return nil
	}
	if s.firstRoot.Model != s.selection.Model {
		if err := c.verifyConnection(snapshot, s.firstRoot, s.firstBinding); err != nil {
			return err
		}
	}
	for _, m := range s.workflowModels {
		provider, _, _ := driver.SplitModelRef(m.Model)
		selected := driver.Selection{Driver: m.Driver, Provider: provider, Model: m.Model}
		if err := c.verifyConnection(snapshot, selected, m.Binding); err != nil {
			return err
		}
		if id := s.workflow.Nodes[m.NodeID].TaskID; id != "" && m.Driver == driver.NativeID {
			if err := c.verifyCompact(snapshot, s.nodes[id].binding.Compact); err != nil {
				return err
			}
		}
	}
	return nil
}
