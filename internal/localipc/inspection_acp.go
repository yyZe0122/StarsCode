package localipc

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type acpInspectHost interface {
	ACPInspect(context.Context, ACPInspectParams) (ACPInspectResult, error)
}

// The caller can only select an existing declaration. No launch override
// or arbitrary protocol parameters are accepted on the inspection channel.
type ACPInspectParams struct {
	ProviderID       string `json:"provider_id"`
	ExpectedRevision string `json:"expected_revision"`
	Workspace        string `json:"workspace"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}

func (p ACPInspectParams) Valid() bool {
	return driver.ValidMachineID(p.ProviderID) && officialDigest.MatchString(p.ExpectedRevision) &&
		filepath.IsAbs(p.Workspace) && utf8.ValidString(p.Workspace) && !strings.ContainsRune(p.Workspace, 0) &&
		p.TimeoutMS >= 0 && p.TimeoutMS <= 10000
}

func decodeACPInspectParams(o object) (any, error) {
	p := ACPInspectParams{TimeoutMS: 5000}
	if o.decode(map[string]any{
		"provider_id": &p.ProviderID, "expected_revision": &p.ExpectedRevision, "workspace": &p.Workspace,
	}, map[string]any{"timeout_ms": &p.TimeoutMS}) != nil || p.TimeoutMS == 0 || !p.Valid() {
		return nil, errInspectionParams
	}
	return p, nil
}

type ACPInspectResult struct {
	ACPInspect ACPInspectReport `json:"acp_inspect"`
}

type ACPInspectReport struct {
	ProviderID       string            `json:"provider_id"`
	ExpectedRevision string            `json:"expected_revision"`
	State            string            `json:"state"`
	ProtocolVersion  int               `json:"protocol_version"`
	AgentName        string            `json:"agent_name,omitempty"`
	AgentVersion     string            `json:"agent_version,omitempty"`
	ResumeMethod     string            `json:"resume_method,omitempty"`
	Options          []ACPSelectOption `json:"options"`
}

func (ACPInspectReport) String() string     { return "ACPInspectReport{redacted}" }
func (r ACPInspectReport) GoString() string { return r.String() }

type ACPSelectOption struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Category     string           `json:"category,omitempty"`
	CurrentValue string           `json:"current_value"`
	Values       []ACPSelectValue `json:"values"`
}

type ACPSelectValue struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

func (r ACPInspectReport) Matches(p ACPInspectParams) bool {
	return r.ProviderID == p.ProviderID && r.ExpectedRevision == p.ExpectedRevision
}

func decodeACPInspectReport(o object) (any, error) {
	var r ACPInspectReport
	if o.decode(map[string]any{
		"provider_id": &r.ProviderID, "expected_revision": &r.ExpectedRevision, "state": &r.State,
		"protocol_version": &r.ProtocolVersion, "options": &r.Options,
	}, map[string]any{
		"agent_name": &r.AgentName, "agent_version": &r.AgentVersion, "resume_method": &r.ResumeMethod,
	}) != nil || o["agent_name"] != nil && r.AgentName == "" || o["agent_version"] != nil && r.AgentVersion == "" ||
		o["resume_method"] != nil && r.ResumeMethod == "" || !r.Valid() {
		return nil, errInspectionResult
	}
	return ACPInspectResult{r}, nil
}

func (p *ACPSelectOption) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"id": &p.ID, "name": &p.Name, "current_value": &p.CurrentValue, "values": &p.Values,
	}, map[string]any{"category": &p.Category}) != nil || o["category"] != nil && p.Category == "" {
		return errInspectionResult
	}
	return nil
}

func (v *ACPSelectValue) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"value": &v.Value, "name": &v.Name}, nil) != nil {
		return errInspectionResult
	}
	return nil
}

func validACPText(s string) bool {
	return validOfficialText(s) && !sensitiveCandidate.MatchString(s)
}

// Validate the same bounded projection on both sides of the connection.
// A failed check cannot carry partial selections or claims of support.
func (r ACPInspectReport) Valid() bool {
	if !driver.ValidMachineID(r.ProviderID) || !officialDigest.MatchString(r.ExpectedRevision) ||
		r.Options == nil || len(r.Options) > MaxOfficialModels {
		return false
	}
	if r.State == "failed" {
		return r.ProtocolVersion == 0 && r.AgentName == "" && r.AgentVersion == "" && r.ResumeMethod == "" && len(r.Options) == 0
	}
	if r.State != "ok" || r.ProtocolVersion != 1 ||
		r.ResumeMethod != "" && r.ResumeMethod != "session/resume" && r.ResumeMethod != "session/load" ||
		r.AgentName != "" && !validACPText(r.AgentName) || r.AgentVersion != "" && !validACPText(r.AgentVersion) {
		return false
	}
	ids := make(map[string]bool, len(r.Options))
	for _, o := range r.Options {
		if !validACPText(o.ID) || ids[o.ID] || !validACPText(o.Name) || o.Category != "" && !validACPText(o.Category) ||
			len(o.Values) == 0 || len(o.Values) > MaxOfficialModels {
			return false
		}
		ids[o.ID] = true
		values := make(map[string]bool, len(o.Values))
		for _, v := range o.Values {
			if !validACPText(v.Value) || values[v.Value] || !validACPText(v.Name) {
				return false
			}
			values[v.Value] = true
		}
		if !values[o.CurrentValue] {
			return false
		}
	}
	return true
}
