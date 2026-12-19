package claude

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	permissionRulesID    = "permission-rules-1"
	disallowedDelegation = "Agent,Task,Workflow,SendMessage"
	disallowedTools      = disallowedDelegation + ",mcp__*"
)

var errPermissionPolicy = providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))

func bypassRefused(message string) bool {
	return strings.Contains(message, "--dangerously-skip-permissions cannot be used") ||
		strings.Contains(message, "bypassPermissions not supported in restricted mode") ||
		strings.Contains(message, "disableBypassPermissionsMode")
}

var builtinTools = []string{"Bash", "Write", "Edit", "NotebookEdit", "Read", "Glob", "Grep", "AskUserQuestion"}

type requiredDenialsKey struct{}

// Only whole-tool denials have both a direct CLI mapping and an active
// list_permission_rules receipt. Do not translate path, command or MCP globs
// into a different grammar or assume that bypass mode honors ask rules.
func nativeDenials(rules driver.PermissionRuleSummary) ([]string, error) {
	if !rules.Restricted {
		return nil, nil
	}
	var names []string
	for tool := range strings.SplitSeq(rules.DeniedTools, ",") {
		switch tool {
		case "shell":
			names = append(names, "Bash")
			if runtime.GOOS == "windows" {
				names = append(names, "PowerShell")
			}
		case "read":
			names = append(names, "Read")
		case "write":
			names = append(names, "Write")
		case "edit":
			names = append(names, "Edit", "NotebookEdit")
		case "grep":
			names = append(names, "Grep")
		case "glob":
			names = append(names, "Glob")
		case "ask_user":
			names = append(names, "AskUserQuestion")
		default:
			return nil, driver.OfficialPermissionUnavailable
		}
	}
	return names, nil
}

func launchTools() string {
	names := strings.Join(builtinTools, ",")
	if runtime.GOOS == "windows" {
		return names + ",PowerShell"
	}
	return names
}

func allowedTool(name string, tools driver.HostTools) bool {
	short, host := strings.CutPrefix(name, hostMCPPrefix)
	return slices.Contains(builtinTools, name) || (name == "PowerShell" && runtime.GOOS == "windows") ||
		(host && tools.Allows(short))
}

func (h *Handle) checkPermissionRules(ctx context.Context, frames <-chan streamFrame) error {
	if err := h.send(ctx, map[string]any{
		"type": "control_request", "request_id": permissionRulesID,
		"request": map[string]string{"subtype": "list_permission_rules"},
	}, false); err != nil {
		return err
	}
	for {
		frame, err := h.next(ctx, frames)
		if err != nil {
			return err
		}
		switch frame.Type {
		case "system", "keep_alive", "rate_limit_event":
			continue
		case "control_request":
			if frame.mcp == nil {
				return errPermissionPolicy
			}
			if err := h.replyBeforeTurn(ctx, frame); err != nil {
				return err
			}
		case "control_response":
			if !frame.rootControl(h.ref) {
				return errPermissionPolicy
			}
			required, _ := ctx.Value(requiredDenialsKey{}).([]string)
			return h.verifyPermissionRules(frame.Response, required...)
		default:
			return errors.New("unexpected Claude Code frame during permission policy verification")
		}
	}
}

func (h *Handle) verifyPermissionRules(raw json.RawMessage, required ...string) error {
	var reply struct {
		Subtype  string `json:"subtype"`
		ID       string `json:"request_id"`
		Response struct {
			State struct {
				Rules []struct {
					Behavior    string `json:"behavior"`
					Rule        string `json:"rule"`
					NotInEffect bool   `json:"notInEffect"`
				} `json:"rules"`
				Directories []struct {
					Path string `json:"path"`
				} `json:"workspaceDirectories"`
				Cwd         string            `json:"originalCwd"`
				ManagedOnly *bool             `json:"managedOnly"`
				Withheld    bool              `json:"withheld"`
				Errors      []json.RawMessage `json:"errors"`
			} `json:"state"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Subtype != "success" || reply.ID != permissionRulesID {
		return errPermissionPolicy
	}
	state := reply.Response.State
	if state.Rules == nil || state.Directories == nil || state.ManagedOnly == nil || state.Withheld ||
		len(state.Errors) != 0 || !sameWorkspace(state.Cwd, h.workspace) {
		return errPermissionPolicy
	}
	for _, dir := range state.Directories {
		if !sameWorkspace(dir.Path, h.workspace) {
			return errPermissionPolicy
		}
	}
	denied := make(map[string]bool)
	ask := make(map[string]bool)
	host := h.hostTools.Names(hostMCPPrefix)
	for _, rule := range state.Rules {
		if rule.Rule == "" {
			return errPermissionPolicy
		}
		switch rule.Behavior {
		case "allow":
			// Allow rules have no effect in bypassPermissions. In default
			// mode only a rule deactivated by managed policy is safe.
			if h.permissionMode != "bypassPermissions" && (!rule.NotInEffect || !*state.ManagedOnly) {
				return errPermissionPolicy
			}
		case "deny":
			if !rule.NotInEffect {
				for _, name := range host {
					if coversHostTool(rule.Rule, name) {
						return errPermissionPolicy
					}
				}
				denied[rule.Rule] = true
			}
		case "ask":
			for _, name := range host {
				if !rule.NotInEffect && coversHostTool(rule.Rule, name) {
					ask[name] = true
				}
			}
		default:
			return errPermissionPolicy
		}
	}
	// Task is the legacy spelling of Agent; the CLI can normalize the alias.
	if (!denied["Agent"] && !denied["Task"]) || !denied["Workflow"] || !denied["SendMessage"] ||
		(len(host) == 0 && !denied["mcp__*"]) {
		return errPermissionPolicy
	}
	for _, name := range required {
		if !denied[name] {
			return errPermissionPolicy
		}
	}
	h.taskApprovalRequired = ask
	return nil
}

func coversHostTool(rule, name string) bool {
	tool, _, _ := strings.Cut(rule, "(")
	switch strings.TrimSpace(tool) {
	case "*", "mcp__*", "mcp__" + hostMCPServer, hostMCPPrefix + "*", name:
		return true
	default:
		return false
	}
}

type reportedTools []string

func (h *Handle) observePolicy(frame streamFrame) error {
	if frame.Type != "system" || !frame.rootOf(h.ref) || frame.IsReplay {
		return nil
	}
	switch frame.Subtype {
	case "status":
		if frame.PermissionMode != "" && frame.PermissionMode != h.permissionMode {
			return errPermissionPolicy
		}
	case "init":
		if frame.PermissionMode != h.permissionMode || len(frame.Tools) == 0 || !h.verifyMCPServers(frame.MCPServers) ||
			(frame.Cwd != "" && !sameWorkspace(frame.Cwd, h.workspace)) {
			return errPermissionPolicy
		}
		names := reportedTools(frame.Tools)
		slices.Sort(names)
		for i, name := range names {
			if !allowedTool(name, h.hostTools) || (i != 0 && names[i-1] == name) {
				return errPermissionPolicy
			}
		}
		for _, name := range h.hostTools.Names(hostMCPPrefix) {
			if !slices.Contains(names, name) {
				return errPermissionPolicy
			}
		}
		if previous := h.initTools.Load(); previous != nil && !slices.Equal(*previous, names) {
			return errPermissionPolicy
		}
		h.initTools.Store(&names)
	}
	return nil
}

func (h *Handle) verifyMCPServers(servers []json.RawMessage) bool {
	if h.hostTools == (driver.HostTools{}) {
		return servers != nil && len(servers) == 0
	}
	if len(servers) != 1 {
		return false
	}
	var server reportedMCPServer
	return json.Unmarshal(servers[0], &server) == nil && server.isHost() && server.Status == "connected"
}
