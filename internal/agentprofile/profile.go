// Package agentprofile validates and resolves declarative agent templates.
package agentprofile

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const MaxProfileBytes = 128 << 10

type State string
type Kind string
type Worktree string

const (
	Active   State = "active"
	Archived State = "archived"

	Star   Kind = "star"
	Planet Kind = "planet"

	Inherit  Worktree = "inherit"
	Isolated Worktree = "isolated"

	DefaultSlot = "default"
	Text        = "text"
	Image       = "image"
	Video       = "video"
)

type Binding struct {
	Driver string `json:"driver,omitempty"`
	Model  string `json:"model,omitempty"`
	Slot   string `json:"slot,omitempty"`
}

func (b Binding) valid() bool {
	if b.Slot != "" {
		return b == (Binding{Slot: DefaultSlot})
	}
	_, _, ok := driver.SplitModelRef(b.Model)
	return ok && driver.SelectionValue(b.Driver)
}

// Field order is part of the revision. Scope and revision come from the host.
type ProfileV1 struct {
	SchemaVersion     int         `json:"schema_version"`
	ProfileID         string      `json:"profile_id"`
	DisplayName       string      `json:"display_name"`
	State             State       `json:"state"`
	Kind              Kind        `json:"kind"`
	Role              string      `json:"role"`
	InitialPrompt     string      `json:"initial_prompt"`
	Binding           Binding     `json:"binding"`
	Mode              driver.Mode `json:"mode"`
	PermissionCeiling []string    `json:"permission_ceiling"`
	Worktree          Worktree    `json:"worktree"`
	InputModalities   []string    `json:"input_modalities"`
	OutputModalities  []string    `json:"output_modalities"`
}

var effects = map[string]driver.Permission{
	"file_write": driver.FileWrite,
	"shell":      driver.Shell,
	"mcp":        driver.MCP,
	"task":       driver.Task,
}

// Permissions returns the declared upper bound, including an explicit zero.
func (p ProfileV1) Permissions() driver.Permission {
	var mask driver.Permission
	for _, name := range p.PermissionCeiling {
		mask |= effects[name]
	}
	return mask
}

// CheckModalities checks an ordinary text request and text response.
func (p ProfileV1) CheckModalities() error {
	return p.CheckTurnModalities(Text, Text)
}

// CheckTurnModalities checks only the requested directions. An empty
// direction is not sent to the model, e.g. a host-supplied seed output.
func (p ProfileV1) CheckTurnModalities(input, output string) error {
	allows := func(set []string, modality string) bool {
		return modality == "" || set == nil && modality == Text || slices.Contains(set, modality)
	}
	if !allows(p.InputModalities, input) || !allows(p.OutputModalities, output) {
		return driver.ModalityUnsupported
	}
	return nil
}

var crlf = regexp.MustCompile(`\r+\n`)

func (p ProfileV1) normalize() (ProfileV1, error) {
	switch {
	case p.SchemaVersion != 1:
		return ProfileV1{}, errors.New("profile: expected schema_version 1")
	case !driver.ValidProfileID(p.ProfileID):
		return ProfileV1{}, errors.New("profile: invalid profile_id")
	case !utf8.ValidString(p.DisplayName) || strings.TrimSpace(p.DisplayName) == "":
		return ProfileV1{}, errors.New("profile: invalid display_name")
	case p.State != Active && p.State != Archived:
		return ProfileV1{}, errors.New("profile: invalid state")
	case p.Kind != Star && p.Kind != Planet:
		return ProfileV1{}, errors.New("profile: invalid kind")
	case !driver.ValidRole(p.Role):
		return ProfileV1{}, errors.New("profile: invalid role")
	case !utf8.ValidString(p.InitialPrompt):
		return ProfileV1{}, errors.New("profile: invalid initial_prompt")
	case !p.Binding.valid():
		return ProfileV1{}, errors.New("profile: invalid binding")
	case !p.Mode.Valid():
		return ProfileV1{}, errors.New("profile: invalid mode")
	case p.Worktree != Inherit && p.Worktree != Isolated:
		return ProfileV1{}, errors.New("profile: invalid worktree")
	case p.PermissionCeiling == nil:
		return ProfileV1{}, errors.New("profile: missing permission_ceiling")
	}
	p.InitialPrompt = crlf.ReplaceAllString(p.InitialPrompt, "\n")
	p.PermissionCeiling = slices.Clone(p.PermissionCeiling)
	slices.Sort(p.PermissionCeiling)
	for i, name := range p.PermissionCeiling {
		if effects[name] == 0 || i > 0 && name == p.PermissionCeiling[i-1] {
			return ProfileV1{}, errors.New("profile: invalid or repeated permission")
		}
	}
	p.InputModalities = modalities(p.InputModalities)
	p.OutputModalities = modalities(p.OutputModalities)
	if len(p.InputModalities) == 0 || len(p.OutputModalities) == 0 {
		return ProfileV1{}, errors.New("profile: empty, invalid or repeated modality")
	}
	return p, nil
}

func modalities(values []string) []string {
	if values == nil {
		return []string{Text}
	}
	set := slices.Clone(values)
	slices.Sort(set)
	for i, name := range set {
		if name != Text && name != Image && name != Video || i > 0 && name == set[i-1] {
			return nil
		}
	}
	return set
}
