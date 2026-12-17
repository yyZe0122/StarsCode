package core

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// The local-command version identifies the host contract. An agent's
// self-reported name and version are neither required nor binding evidence.
type acpProfileRecord struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

var v2LocalACP = acpProfileRecord{Name: v2LocalCommand, Version: "1"}

func (p acpProfileRecord) localCommand() bool { return p == v2LocalACP }

// Only an ordinary local command can participate in host task dispatch.
// Its binding includes the profile and verified local scope, even on a child.
func localACPBinding(selected driver.Selection, scope officialScope, b sessionBinding) bool {
	_, model, _ := driver.SplitModelRef(selected.Model)
	identity := bindingHash(v2ACPDriver, selected.Provider, v2LocalCommand, "local", model, string(scope))
	return scope != "" && b.Identity == identity && b.AuthFields == "" && b.PermissionMode == "" &&
		b.HostTools.TaskRegistered == (selected.Permission&driver.Task != 0)
}

func (p *acpProfileRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"name": &p.Name, "version": &p.Version}, nil)
}

func (s *treeState) checkACPProfile(row startRecord, rule v2DriverRule) error {
	if rule.profile.Name == "" {
		if row.ACPProfile != nil {
			return errors.New("unexpected ACP profile on a non-ACP start")
		}
		return nil
	}
	p := row.ACPProfile
	if p == nil {
		return errors.New("missing committed ACP profile")
	}
	if p.localCommand() {
		if !localACPBinding(driver.Selection(row.Selection), row.OfficialScope, row.Binding) ||
			row.Profile != (profileRecord{}) || row.hasWorkflowHeader() || row.WorkflowAttempt != nil ||
			row.Rules == nil || row.Rules.Bytes != 0 {
			return errors.New("invalid local-command ACP root")
		}
	} else if (*p != (acpProfileRecord{}) && *p != rule.profile) || row.Binding.ACPModeSHA256 != "" || row.Binding.TurnEffort != "" ||
		row.Selection.Permission&driver.Task != 0 || row.Binding.HostTools != (driver.HostTools{}) {
		return errors.New("invalid committed ACP profile, version or selectors")
	}
	if bound, known := s.rootBackends[identityOf(driver.Selection(row.Selection))]; known && bound.acpProfile != *p {
		return errors.New("committed ACP root changed its profile")
	}
	return nil
}

// encoding/json replaces malformed Unicode escapes, which could otherwise
// cause distinct session IDs to decode to the same reference.
func losslessBackendRef(raw []byte, ref string) bool {
	if !utf8.Valid(raw) {
		return false
	}
	if !strings.ContainsRune(ref, utf8.RuneError) {
		return true
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		code, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if !utf16.IsSurrogate(rune(code)) {
			continue
		}
		if code >= 0xdc00 || i+6 >= len(raw)-1 || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
