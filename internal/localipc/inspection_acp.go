package localipc

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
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
	Reason           string               `json:"reason,omitempty"`
	Capabilities     *ACPCapabilities     `json:"capabilities,omitempty"`
	AuthMethods      []ACPAuthMethod      `json:"auth_methods,omitempty"`
	Failure          *providerapi.Failure `json:"failure,omitempty"`
	ProviderID       string               `json:"provider_id"`
	ExpectedRevision string               `json:"expected_revision"`
	State            string               `json:"state"`
	ProtocolVersion  int                  `json:"protocol_version"`
	AgentName        string               `json:"agent_name,omitempty"`
	AgentVersion     string               `json:"agent_version,omitempty"`
	ResumeMethod     string               `json:"resume_method,omitempty"`
	Options          []ACPSelectOption    `json:"options"`
}

func (ACPInspectReport) String() string     { return "ACPInspectReport{redacted}" }
func (r ACPInspectReport) GoString() string { return r.String() }

type ACPSelectOption struct {
	Type         string           `json:"type"`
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

type ACPAuthMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type ACPCapabilities struct {
	Load                  bool `json:"load"`
	Resume                bool `json:"resume"`
	List                  bool `json:"list"`
	Close                 bool `json:"close"`
	Delete                bool `json:"delete"`
	Options               bool `json:"options"`
	Title                 bool `json:"title"`
	SystemPrompt          bool `json:"system_prompt"`
	Override              bool `json:"override"`
	AdditionalDirectories bool `json:"additional_directories"`
	Image                 bool `json:"image"`
	Audio                 bool `json:"audio"`
	EmbeddedContext       bool `json:"embedded_context"`
	HTTP                  bool `json:"http"`
	SSE                   bool `json:"sse"`
	Logout                bool `json:"logout"`
}

func (c *ACPCapabilities) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"load": &c.Load, "resume": &c.Resume, "list": &c.List, "close": &c.Close, "delete": &c.Delete,
		"options": &c.Options, "title": &c.Title, "system_prompt": &c.SystemPrompt, "override": &c.Override,
		"additional_directories": &c.AdditionalDirectories, "image": &c.Image, "audio": &c.Audio, "embedded_context": &c.EmbeddedContext,
		"http": &c.HTTP, "sse": &c.SSE, "logout": &c.Logout,
	}, nil) != nil {
		return errInspectionResult
	}
	return nil
}

func (m *ACPAuthMethod) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"id": &m.ID, "name": &m.Name, "type": &m.Type}, nil) != nil {
		return errInspectionResult
	}
	return nil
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
		"failure": &r.Failure, "agent_name": &r.AgentName, "agent_version": &r.AgentVersion, "resume_method": &r.ResumeMethod,
		"reason": &r.Reason, "capabilities": &r.Capabilities, "auth_methods": &r.AuthMethods,
	}) != nil || o["agent_name"] != nil && r.AgentName == "" || o["agent_version"] != nil && r.AgentVersion == "" ||
		o["resume_method"] != nil && r.ResumeMethod == "" || !r.Valid() {
		return nil, errInspectionResult
	}
	return ACPInspectResult{r}, nil
}

func (p *ACPSelectOption) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"id": &p.ID, "name": &p.Name, "current_value": &p.CurrentValue, "values": &p.Values, "type": &p.Type,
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
// An authentication refusal can carry the successful initialize snapshot
// so a user can choose a method. Never show an unconfirmed selection.
func (r ACPInspectReport) Valid() bool {
	if r.Failure != nil && (!r.Failure.Valid() || r.State != "failed") {
		return false
	}
	if !driver.ValidMachineID(r.ProviderID) || !officialDigest.MatchString(r.ExpectedRevision) ||
		r.Options == nil || len(r.Options) > MaxOfficialModels {
		return false
	}
	if r.State == "failed" {
		if r.Failure == nil || len(r.Options) != 0 ||
			r.Reason != r.Failure.Code && !(r.Reason == "deadline_exceeded" && r.Failure.Code == "command_failed") {
			return false
		}
		if r.Failure.Code != "rpc_authentication" || r.ProtocolVersion == 0 {
			return r.ProtocolVersion == 0 && r.AgentName == "" && r.AgentVersion == "" && r.ResumeMethod == "" && r.Capabilities == nil && len(r.AuthMethods) == 0
		}
	} else if r.State != "ok" || r.Reason != "" {
		return false
	}
	if r.ProtocolVersion != 1 || r.Capabilities == nil || len(r.AuthMethods) > MaxOfficialModels ||
		r.Capabilities.Override && !r.Capabilities.SystemPrompt ||
		r.AgentName != "" && !validACPText(r.AgentName) || r.AgentVersion != "" && !validACPText(r.AgentVersion) {
		return false
	}
	resume := ""
	if r.Capabilities.Resume {
		resume = "session/resume"
	} else if r.Capabilities.Load {
		resume = "session/load"
	}
	if resume != r.ResumeMethod {
		return false
	}
	auth := make(map[string]bool)
	for _, m := range r.AuthMethods {
		if auth[m.ID] || !validACPText(m.ID) || !validACPText(m.Name) || !validACPText(m.Type) {
			return false
		}
		auth[m.ID] = true
	}
	ids := make(map[string]bool, len(r.Options))
	for _, o := range r.Options {
		switch o.Type {
		case "select":
		case "boolean":
			if len(o.Values) != 2 || o.Values[0].Value != "true" || o.Values[1].Value != "false" {
				return false
			}
		case "legacy":
			if o.ID != o.Category || o.ID != "model" && o.ID != "mode" {
				return false
			}
		default:
			return false
		}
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
