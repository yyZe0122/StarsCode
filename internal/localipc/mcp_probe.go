package localipc

import (
	"context"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type mcpProbeHost interface {
	MCPProbe(context.Context, MCPProbeParams) (ConfigGetResult, error)
}

func (p MCPProbeParams) Valid() bool {
	return providerconfig.ValidMCPServerName(p.ServerID) && officialDigest.MatchString(p.ExpectedRevision) &&
		filepath.IsAbs(p.Workspace) && utf8.ValidString(p.Workspace) && !strings.ContainsRune(p.Workspace, 0)
}

func (p MCPProbeParams) probeReply() MCPProbeParams { return p }

// The config envelope binds a private probe reply to the saved revision.
// It cannot satisfy a config_get request (or vice versa).
func (p MCPProbeParams) matches(value any) bool {
	r, ok := value.(ConfigGetResult)
	report := r.Config.MCPProbe
	return ok && report != nil && r.Config.validMCP() && r.Config.SavedRevision == p.ExpectedRevision &&
		report.ServerID == p.ServerID && report.Workspace == p.Workspace
}

func (r MCPProbeReport) Valid() bool {
	if !providerconfig.ValidMCPServerName(r.ServerID) || !filepath.IsAbs(r.Workspace) || r.Tools == nil {
		return false
	}
	switch r.Status {
	case "disabled", "credential_unavailable", "failed", "invalid_response":
		return len(r.Tools) == 0
	case "ok":
		seen := make(map[string]bool, len(r.Tools))
		for _, tool := range r.Tools {
			name := tool.Name
			if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "@?#") || strings.Contains(name, "://") ||
				strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.IndexFunc(name, unicode.IsSpace) >= 0 || seen[name] {
				return false
			}
			seen[name] = true
		}
		return true
	}
	return false
}

func (v ConfigView) validMCP() bool {
	if v.MCP == nil && v.MCPProbe == nil {
		return true
	}
	if v.State != "editable" || v.Provider != nil || v.Model != nil || v.Roles != nil || v.Failure != nil || v.Diagnostic != nil {
		return false
	}
	if v.MCPProbe != nil {
		return v.MCP == nil && v.MCPProbe.Valid()
	}
	return v.MCP.Servers != nil
}
