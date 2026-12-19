package agentenv

import "github.com/yyZe0122/starscode/v2/pkg/providerapi"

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
