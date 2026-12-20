package agentenv

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// OfficialProgram describes one local installation. Only a verified CLI can
// supply an executable for an explicitly saved connection.
type OfficialProgram struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	State      string `json:"state"`
	Version    string `json:"version,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	Executable string `json:"executable,omitempty"`
	// Only the selected program's failure belongs on the discovery report.
	Failure *providerapi.Failure `json:"-"`
}

// OfficialModel retains the exact argument accepted by the selected CLI.
type OfficialModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Hidden        bool     `json:"hidden,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
}

// AddEffort ignores malformed and duplicate options. A false result rejects
// the whole report rather than presenting a truncated list as complete.
func (m *OfficialModel) AddEffort(level string) bool {
	if !providerconfig.ValidEffortToken(level) || slices.Contains(m.Efforts, level) {
		return true
	}
	if len(m.Efforts) == providerconfig.MaxOfficialEfforts {
		return false
	}
	m.Efforts = append(m.Efforts, level)
	return true
}

// EffortPermit is held only for the selected invocation. The host owns
// report expiry, supersession and account changes.
type EffortPermit struct {
	Product, Model, Level string
	Verify                func(installation, scope string, account Account) bool
}

// Matches rejects unproved new levels before preparing any directories.
func (p *EffortPermit) Matches(product, model, level string) bool {
	if p == nil {
		return level == "" || providerconfig.OfflineOfficialEffort(product, level)
	}
	return p.Product == product && p.Model == model && p.Level == level && providerconfig.ValidEffortToken(level)
}

// Current rechecks a prepared invocation, including any new account evidence.
func (p *EffortPermit) Current(a Account) bool {
	return p == nil || p.Verify("", "", a)
}

// Allows checks the verified executable before sending the option to it.
func (p *EffortPermit) Allows(l Launch, product, model, level string) bool {
	if !p.Matches(product, model, level) {
		return false
	}
	if p == nil {
		return true
	}
	version := l.CodexVersion
	if product == providerconfig.ClaudeDriver {
		version = l.ClaudeVersion
	}
	return l.LocalAuth && p.Verify(ProgramID(product, l.Path, version), l.OfficialScope, Account{})
}
