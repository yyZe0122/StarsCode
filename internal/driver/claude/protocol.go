package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	initializeID     = "initialize-1"
	sessionStartHook = "session-start"
)

type streamFrame struct {
	Type            string            `json:"type"`
	RequestID       string            `json:"request_id"`
	Request         json.RawMessage   `json:"request"`
	Response        json.RawMessage   `json:"response"`
	SessionID       *string           `json:"session_id"`
	ParentToolUseID *string           `json:"parent_tool_use_id"`
	AgentID         *string           `json:"agent_id"`
	UUID            string            `json:"uuid"`
	UserUUID        string            `json:"user_message_uuid"`
	UserUUIDs       []string          `json:"user_message_uuids"`
	IsReplay        bool              `json:"isReplay"`
	Message         json.RawMessage   `json:"message"`
	Event           json.RawMessage   `json:"event"`
	Subtype         string            `json:"subtype"`
	IsError         *bool             `json:"is_error"`
	TerminalReason  string            `json:"terminal_reason"`
	StopReason      string            `json:"stop_reason"`
	DeferredToolUse json.RawMessage   `json:"deferred_tool_use"`
	Result          json.RawMessage   `json:"result"`
	Usage           json.RawMessage   `json:"usage"`
	ModelUsage      json.RawMessage   `json:"modelUsage"`
	TotalCostUSD    json.RawMessage   `json:"total_cost_usd"`
	RateLimitInfo   json.RawMessage   `json:"rate_limit_info"`
	ContextUsage    json.RawMessage   `json:"context_usage"`
	PermissionMode  string            `json:"permissionMode"`
	Tools           []string          `json:"tools"`
	MCPServers      []json.RawMessage `json:"mcp_servers"`
	Cwd             string            `json:"cwd"`
	fallbackScope   string
	echo            *replayContent
	mcp             *mcpRequest
	taskPolicyReady bool
	handoffReady    bool
	receivedAt      time.Time
	bytes           int
}

func (f streamFrame) rootOf(ref string) bool {
	return f.SessionID != nil && *f.SessionID == ref && f.ParentToolUseID == nil && f.AgentID == nil
}

func (f streamFrame) rootControl(ref string) bool {
	return !f.IsReplay && f.ParentToolUseID == nil && f.AgentID == nil && (f.SessionID == nil || *f.SessionID == ref)
}

func (f streamFrame) belongsToUser(uuid string) bool {
	if len(f.UserUUIDs) != 0 {
		return slices.Contains(f.UserUUIDs, uuid)
	}
	return f.UserUUID == "" || f.UserUUID == uuid
}

// Decode these optional notices separately so an unknown variant cannot
// invalidate unrelated frames. Only the scope crosses the output boundary.
func fallbackScope(line []byte) string {
	var notice struct {
		Trigger       string          `json:"trigger"`
		Direction     string          `json:"direction"`
		OriginalModel string          `json:"original_model"`
		FallbackModel string          `json:"fallback_model"`
		Scope         json.RawMessage `json:"scope"`
	}
	if json.Unmarshal(line, &notice) != nil || notice.Trigger != "refusal" {
		return ""
	}
	switch notice.Direction {
	case "retry", "revert", "sticky":
	default:
		return ""
	}
	from, to := notice.OriginalModel, notice.FallbackModel
	if !driver.SelectionValue(from) || !driver.SelectionValue(to) || !ValidModelID(from) || !ValidModelID(to) || from == to {
		return ""
	}
	if notice.Scope == nil {
		return "session"
	}
	var scope string
	if json.Unmarshal(notice.Scope, &scope) != nil || scope != "session" && scope != "local" {
		return ""
	}
	return scope
}

type initializeResponse struct {
	Subtype   string                `json:"subtype"`
	RequestID string                `json:"request_id"`
	Error     string                `json:"error"`
	Response  providerconfig.Fields `json:"response"`
}

type hookCallback struct {
	Subtype    string `json:"subtype"`
	CallbackID string `json:"callback_id"`
	Input      struct {
		Event     string `json:"hook_event_name"`
		SessionID string `json:"session_id"`
		Cwd       string `json:"cwd"`
		Source    string `json:"source"`
	} `json:"input"`
}

func bindSession(work, startup context.Context, cmd *exec.Cmd, ref, version, source, permissionMode string, spec driver.TurnSpec, binding Binding) (*Handle, error) {
	p, refused, err := startManaged(cmd)
	if err != nil {
		return nil, err
	}
	h := newHandle(work, p, ref)
	h.model, h.priorCost = binding.ModelID, binding.PriorCost
	h.permissionMode = permissionMode
	h.workspace, h.rules, h.resuming = cmd.Dir, spec.Rules, source == "resume"
	h.hostTools, h.workflowStar, h.promptLanguage = spec.HostTools, spec.WorkflowStar, spec.PromptLanguage
	h.retainedWorkflowTools = spec.RetainedWorkflowTools
	frames, bound := make(chan streamFrame), make(chan struct{})
	go h.readStdout(frames, bound)
	if err := h.initialize(startup, frames, version, source, spec.InvocationPrompt(hostMCPPrefix)); err != nil {
		cleanup, cancel := failureCleanup(startup)
		defer cancel()
		stopped := h.shutdown(cleanup)
		// A process can exit as its last frame is reaching the reader.
		if errors.Is(err, errProcessExit) || errors.Is(err, errClosing) {
			err = h.streamFailureOr(err)
		}
		if permissionMode == "bypassPermissions" && workError(startup) == nil {
			select {
			case blocked := <-refused:
				if blocked {
					err = errPermissionPolicy
				}
			case <-cleanup.Done():
			}
		}
		if cause := workError(work); cause != nil {
			err = cause
		}
		return nil, errors.Join(fmt.Errorf("Claude Code session binding: %w", err), stopped)
	}
	close(bound)
	return h, nil
}

func (h *Handle) initialize(ctx context.Context, frames <-chan streamFrame, version, source, delegation string) error {
	// Claude accepts one append string. Keep the rule bundle itself intact
	// for the receipt, including an empty bundle with a nonempty directory.
	if delegation != "" && h.rules.Text != "" {
		delegation += "\n\n"
	}
	initialize := map[string]any{
		"subtype": "initialize", "appendSystemPrompt": delegation + h.rules.Text, "systemPromptSnapshot": false,
		"hooks": map[string][]map[string]any{
			"SessionStart": {{"hookCallbackIds": []string{sessionStartHook}}},
		},
	}
	if h.hostTools != (driver.HostTools{}) {
		initialize["sdkMcpServers"] = []string{hostMCPServer}
	}
	request := map[string]any{
		"type": "control_request", "request_id": initializeID, "request": initialize,
	}
	if err := h.send(ctx, request, false); err != nil {
		return err
	}
	var initialized, identified bool
	for !initialized || !identified {
		frame, err := h.next(ctx, frames)
		if err != nil {
			return err
		}
		switch frame.Type {
		case "control_response":
			var reply initializeResponse
			if initialized || !frame.rootControl(h.ref) || json.Unmarshal(frame.Response, &reply) != nil ||
				reply.RequestID != initializeID {
				return providerapi.WithFailure(errors.New("invalid or rejected Claude Code initialize response"), providerapi.OfficialFailure(ID, "protocol_invalid"))
			}
			if reply.Subtype != "success" {
				if h.permissionMode == "bypassPermissions" && bypassRefused(reply.Error) {
					return errPermissionPolicy
				}
				return providerapi.WithFailure(errors.New("invalid or rejected Claude Code initialize response"), providerapi.OfficialFailure(ID, "protocol_invalid"))
			}
			if !matchesVersion(version, reply.Response["claude_code_version"]) {
				return providerapi.WithFailure(errors.New("unexpected Claude version"), providerapi.OfficialFailure(ID, "version_mismatch"))
			}
			account, _ := reply.Response["account"].(providerconfig.Fields)
			h.account = accountSummary(account)
			models, _ := reply.Response["models"].([]any)
			h.model = resolvedModel(h.model, models)
			initialized = true
		case "control_request":
			if frame.mcp != nil {
				if err := h.replyBeforeTurn(ctx, frame); err != nil {
					return err
				}
				continue
			}
			var hook hookCallback
			if identified || !frame.rootControl(h.ref) || frame.RequestID == "" || json.Unmarshal(frame.Request, &hook) != nil ||
				hook.Subtype != "hook_callback" || hook.CallbackID != sessionStartHook || hook.Input.Event != "SessionStart" {
				return fmt.Errorf("unexpected Claude Code control request during binding: %w", errUnexpectedFrame)
			}
			if hook.Input.SessionID != h.ref || !sameWorkspace(hook.Input.Cwd, h.workspace) || hook.Input.Source != source {
				return fmt.Errorf("Claude Code SessionStart identity disagrees with the requested binding: %w", errUnexpectedFrame)
			}
			// Acknowledge the identity callback with no added context or user input.
			if err := h.send(ctx, map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype": "success", "request_id": frame.RequestID, "response": struct{}{},
				},
			}, false); err != nil {
				return err
			}
			identified = true
		case "system", "rate_limit_event":
			// Lifecycle notices are not evidence of a binding.
		case "result":
			return fmt.Errorf("unexpected Claude Code result before session binding: %w", errUnexpectedFrame)
		default:
			return errUnexpectedFrame
		}
	}
	return h.checkPermissionRules(ctx, frames)
}

func sameWorkspace(reported, expected string) bool {
	// The process starts in the canonical directory from agentenv. Compare
	// cleaned native path spellings without opening a peer-supplied path.
	rel, err := filepath.Rel(expected, reported)
	return err == nil && filepath.IsAbs(reported) && rel == "."
}
