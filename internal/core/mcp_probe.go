package core

import (
	"context"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Pin bytes under the config lock, never hold it across process or network
// work. A replacement declaration invalidates the report, without retry.
func (c *Core) mcpInputs(expected string) (providerconfig.Inputs, error) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return in, configFailure(err)
	}
	if in.Revision(c.configKey[:]) != expected {
		return in, localipc.CommandError("config_conflict")
	}
	return in, nil
}

func (c *Core) MCPProbe(ctx context.Context, p localipc.MCPProbeParams) (localipc.ConfigGetResult, error) {
	var result localipc.ConfigGetResult
	if c.ephemeral {
		return result, localipc.CommandError("unsupported_command")
	}
	if !p.Valid() {
		return result, localipc.CommandError("protocol_error")
	}
	path, info, id, err := resolveWorkspace(p.Workspace)
	if err != nil {
		return result, errInvalidWorkspace
	}
	in, err := c.mcpInputs(p.ExpectedRevision)
	if err != nil {
		return result, err
	}
	report := &localipc.MCPProbeReport{ServerID: p.ServerID, Workspace: p.Workspace, Tools: []localipc.MCPProbeTool{}}
	server, main, targetErr := in.MCPProbeTarget(p.ServerID)
	budget := int(agent.MCPTimeout(server) / time.Millisecond)
	i, err := c.beginBoundedInspection(ctx, "mcp/"+p.ServerID, "", 0, budget, budget)
	if err != nil {
		return result, err
	}
	defer i.end()
	switch targetErr {
	case providerconfig.ErrInstanceDisabled:
		report.Status = "disabled"
	case providerconfig.ErrCredential:
		report.Status = "credential_unavailable"
	case nil:
		if err := i.interrupted(); err != nil {
			return result, err
		}
		if !workspaceMatches(path, info, id) {
			return result, errInvalidWorkspace
		}
		tools, err := agent.ProbeMCP(i.ctx, p.ServerID, server, path, func(scope string, failed bool) {
			c.recordReclaim(driver.NativeID, scope, failed)
		})
		// Transport errors, descriptions and schemas may contain arbitrary
		// server text, including reflected credentials. Never serialize them.
		report.Status = "failed"
		if err == agent.ErrInvalidMCPResponse {
			report.Status = "invalid_response"
		} else if err == nil {
			report.Status = "ok"
			var names strings.Builder
			for _, tool := range tools {
				names.WriteString(tool.Name)
				names.WriteByte(0)
				report.Tools = append(report.Tools, localipc.MCPProbeTool{Name: tool.Name, Allowed: server.AllowsTool(tool.Name)})
			}
			if !report.Valid() || c.shouldWithholdInput(names.String()) {
				report.Status, report.Tools = "invalid_response", []localipc.MCPProbeTool{}
			}
		}
	default:
		return result, configFailure(targetErr)
	}
	if !workspaceMatches(p.Workspace, info, id) {
		return result, errInvalidWorkspace
	}
	if _, err := c.mcpInputs(p.ExpectedRevision); err != nil {
		return result, err
	}
	if err := i.interrupted(); err != nil {
		return result, err
	}
	result.Config = localipc.ConfigView{
		Inspection: providerconfig.Inspection{State: "editable", Main: main},
		ActiveFile: &in.Active, SavedRevision: p.ExpectedRevision, MCPProbe: report,
	}
	return result, nil
}
