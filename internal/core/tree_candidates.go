package core

import (
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Steps are the exact prefix of the declaration in order. The last step is
// the selected one, so its one-based ordinal is len(Steps). Keep the empty
// effort explicit: the current configuration must never fill it on resume.
type profileCandidate struct {
	Source string          `json:"source"`
	Steps  []candidateStep `json:"steps"`
}

type candidateStep struct {
	Driver      string `json:"driver"`
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Reason      string `json:"reason"`
	DuplicateOf int    `json:"duplicate_of,omitempty"`
}

func (p *profileCandidate) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"source": &p.Source, "steps": &p.Steps}, nil)
}

func (s *candidateStep) UnmarshalJSON(raw []byte) error {
	var duplicate *int
	if err := decodeRecordFields(raw, map[string]any{
		"driver": &s.Driver, "model": &s.Model, "effort": &s.Effort, "reason": &s.Reason,
	}, map[string]any{"duplicate_of": &duplicate}); err != nil {
		return err
	}
	if duplicate != nil {
		if *duplicate <= 0 {
			return driver.BindingMismatch
		}
		s.DuplicateOf = *duplicate
	}
	return nil
}

func (s candidateStep) valid() bool {
	return s.validEffort() && workflow.ValidModel(s.Model) && !sensitiveInputFormat.MatchString(s.Model)
}

// An ordinary turn records only the effort alongside its existing selection.
// Candidate directories additionally validate the model they disclose.
func (s candidateStep) validTurnEffort() bool {
	if s.Driver == v2ACPDriver {
		return providerconfig.ValidACPThoughtLevel(s.Effort)
	}
	return s.validEffort()
}

func (s candidateStep) validEffort() bool {
	if s.Driver == v2ACPDriver && s.Effort != "" {
		_, _, ok := driver.SplitModelRef(s.Model)
		return ok && providerconfig.ValidACPThoughtLevel(s.Effort)
	}
	b := agentprofile.Binding{Driver: s.Driver, Model: s.Model, Effort: s.Effort}
	_, known := publishedV2DriverRules[s.Driver]
	return known && b.Valid() && !sensitiveInputFormat.MatchString(s.Effort) && !strings.ContainsAny(s.Effort, "\\{}") &&
		!strings.Contains(s.Effort, ":/") && !strings.ContainsFunc(s.Effort, unicode.IsControl)
}

func (p *profileCandidate) selected() candidateStep {
	return p.Steps[len(p.Steps)-1]
}

func (p *profileCandidate) effort() *string {
	if p == nil {
		return nil
	}
	return new(p.selected().Effort)
}

func (p *profileCandidate) equal(other *profileCandidate) bool {
	return p == other || p != nil && other != nil && p.Source == other.Source && slices.Equal(p.Steps, other.Steps)
}

func (p *profileCandidate) validate(required bool, selected driver.Selection) error {
	return p.validateAdmission(required, selected, 0, false, false, false)
}

// On resume the caller has already compared the whole binding with the
// last committed one. Only that exact prefix can contain past rejections.
func (p *profileCandidate) validateAdmission(required bool, selected driver.Selection, count int, fresh, resume, child bool) error {
	if count != 0 && (!fresh || count < 2 || p == nil || p.Source != "profile" || len(p.Steps) > count) {
		return driver.BindingMismatch
	}
	if !required {
		if p != nil {
			return driver.BindingMismatch
		}
		return nil
	}
	if p == nil || len(p.Steps) == 0 || fresh && count == 0 && len(p.Steps) > 1 {
		return driver.BindingMismatch
	}
	switch p.Source {
	case "profile":
	case "default", "handoff", "amend":
		if len(p.Steps) != 1 {
			return driver.BindingMismatch
		}
	default:
		return driver.BindingMismatch
	}
	last := p.selected()
	if last.Driver != selected.Driver || last.Model != selected.Model || last.Reason != "selected" {
		return driver.BindingMismatch
	}
	rejectedThrough := 0
	if resume {
		rejectedThrough = len(p.Steps) - 1
	}
	return p.validateSteps(rejectedThrough, child, false)
}

func (p *profileCandidate) validateSteps(rejectedThrough int, child, exhausted bool) error {
	seen := make(map[agentprofile.Binding]bool)
	for i, step := range p.Steps {
		if !step.valid() || child && !publishedV2DriverRules[step.Driver].canBeChild ||
			(step.DuplicateOf != 0) != (step.Reason == "duplicate") {
			return driver.BindingMismatch
		}
		b := agentprofile.Binding{Driver: step.Driver, Model: step.Model, Effort: step.Effort}
		if seen[b] && step.Reason != "duplicate" {
			return driver.BindingMismatch
		}
		seen[b] = true
		if !exhausted && i == len(p.Steps)-1 {
			if step.Reason != "selected" {
				return driver.BindingMismatch
			}
			break
		}
		switch step.Reason {
		case "rate_limited", "insufficient_quota":
			if step.Driver != driver.NativeID || i >= rejectedThrough {
				return driver.BindingMismatch
			}
		case "instance_missing":
		case "credential_missing", "model_missing":
			if step.Driver != driver.NativeID {
				return driver.BindingMismatch
			}
		case "executable_missing":
			if !publishedV2DriverRules[step.Driver].official {
				return driver.BindingMismatch
			}
		case "duplicate":
			if step.DuplicateOf < 1 || step.DuplicateOf > i {
				return driver.BindingMismatch
			}
			original := p.Steps[step.DuplicateOf-1]
			instance, _, _ := driver.SplitModelRef(step.Model)
			other, _, _ := driver.SplitModelRef(original.Model)
			if original.Reason == "duplicate" || original.Driver != step.Driver || original.Effort != step.Effort || instance != other ||
				(step.Driver != driver.NativeID || original.Reason == "model_missing" || original.Reason == "instance_missing") && step.Model != original.Model {
				return driver.BindingMismatch
			}
		default:
			return driver.BindingMismatch
		}
	}
	return nil
}

// Execution checks the exact frozen declaration as well as the log. Cold
// history never opens a profile, a catalog, or an executable.
func (p *profileCandidate) matches(template agentprofile.ProfileV1) bool {
	if p == nil {
		return false
	}
	if template.Binding.Slot != "" {
		return p.Source == "default" || p.Source == "amend"
	}
	if p.Source != "profile" || len(p.Steps) > 1+len(template.Fallbacks) {
		return false
	}
	for i, b := range template.Bindings()[:len(p.Steps)] {
		s := p.Steps[i]
		if b.Driver != s.Driver || b.Model != s.Model || b.Effort != "" && b.Effort != s.Effort {
			return false
		}
	}
	return true
}
