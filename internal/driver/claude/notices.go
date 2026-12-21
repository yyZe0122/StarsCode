package claude

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var (
	errUnexpectedFrame = providerapi.WithFailure(errors.New("unexpected Claude Code protocol frame"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	errNoticeFailure   = providerapi.WithFailure(errors.New("Claude Code reported an error"), providerapi.OfficialFailure(ID, "driver_unknown"))
	errSessionReset    = providerapi.WithFailure(errors.New("Claude Code replaced the active conversation"), providerapi.OfficialFailure(ID, "session_reset"))
	errToolDeferred    = providerapi.WithFailure(errors.New("Claude Code deferred a tool call"), providerapi.OfficialFailure(ID, "tool_deferred"))
)

// Only discard display messages. They cannot acknowledge a request, open a
// replay gate, or prove anything about the account, permissions or result.
func checkNotice(f providerconfig.Fields, ref, mode string) error {
	kind, _ := f["type"].(string)
	sub, _ := f["subtype"].(string)
	switch kind {
	case "", "control_request", "control_response", "control_cancel_request", "result", "assistant", "user", "stream_event", "error":
		return errUnexpectedFrame
	}
	if kind == "conversation_reset" {
		next, _ := f["new_conversation_id"].(string)
		if ref == "" || f["session_id"] != ref || !ValidSessionID(next) {
			return errUnexpectedFrame
		}
		return errSessionReset
	}
	if kind == "system" && sub == "permission_denied" || mode != "" && f["permissionMode"] != nil && f["permissionMode"] != mode {
		return errPermissionPolicy
	}
	if f["error"] != nil && f["error"] != "" {
		if _, ok := f["error"].(string); !ok {
			return errUnexpectedFrame
		}
		return errNoticeFailure
	}
	if f["is_error"] != nil && f["is_error"] != false || f["errors"] != nil && !emptyList(f["errors"]) ||
		f["prevent_continuation"] != nil && f["prevent_continuation"] != false || f["tag"] == "settings_not_in_effect" ||
		f["level"] == "error" || f["status"] == "failed" || f["status"] == "error" || f["outcome"] == "error" {
		return errNoticeFailure
	}
	if f["request"] != nil || f["response"] != nil || f["result"] != nil || f["terminal_reason"] != nil ||
		f["stop_reason"] != nil || f["deferred_tool_use"] != nil || f["new_conversation_id"] != nil ||
		f["request_id"] != nil && !(kind == "system" && sub == "control_request_progress") {
		return errUnexpectedFrame
	}
	if mode == "dontAsk" && (f["tool_use_id"] != nil || f["tool_name"] != nil || f["tools"] != nil ||
		f["mcp_servers"] != nil || f["plugins"] != nil || f["permission_denials"] != nil ||
		f["model"] != nil || f["fallback_model"] != nil || f["usage"] != nil || f["modelUsage"] != nil ||
		f["local_command"] != nil || f["tool_use"] != nil || f["hook_event"] != nil) {
		return errUnexpectedFrame
	}
	switch f["level"] {
	case nil, "info", "notice", "suggestion", "warning":
	default:
		return errUnexpectedFrame
	}
	session := mode == "default" || mode == "bypassPermissions"
	switch kind {
	case "auth_status":
		// The output can contain sign-in URLs and credentials. Never inspect it.
		if _, ok := f["isAuthenticating"].(bool); !ok {
			return errUnexpectedFrame
		}
		return nil
	case "keep_alive":
		return nil
	case "rate_limit_event":
		if mode == "dontAsk" && f["session_id"] != ref {
			return errUnexpectedFrame
		}
		info, _ := f["rate_limit_info"].(providerconfig.Fields)
		switch info["status"] {
		case "allowed", "allowed_warning":
			return nil
		case "rejected":
			return errNoticeFailure
		}
		return errUnexpectedFrame
	case "prompt_suggestion", "tool_progress", "tool_use_summary":
		if session {
			return nil
		}
		return errUnexpectedFrame
	case "system":
		switch sub {
		case "init", "model_refusal_fallback", "session_writes_lost", "mirror_error", "worker_shutting_down":
			return errUnexpectedFrame
		case "informational", "thinking_tokens":
			return nil
		case "status":
			if f["status"] == nil || f["status"] == "compacting" {
				return nil
			}
		case "session_state_changed":
			if f["state"] == "idle" || f["state"] == "running" {
				return nil
			}
		case "control_request_progress":
			if f["status"] == "started" || f["status"] == "api_retry" && mode != "dontAsk" {
				return nil
			}
		case "hook_started", "hook_progress", "hook_response", "commands_changed", "compact_boundary",
			"task_started", "task_progress", "task_updated", "task_notification", "background_tasks_changed",
			"model_change", "model_refusal_no_fallback", "api_retry", "notification", "memory_recall", "elicitation_complete":
			if session {
				return nil
			}
			return errUnexpectedFrame
		}
	}
	// A new type is skippable only when its entire payload is a display
	// banner. In particular, an unknown control or action is never a notice.
	if f["level"] != nil || kind == "system" && sub == "" {
		display := false
		for key, value := range f {
			switch key {
			case "type", "subtype", "uuid", "session_id", "timestamp", "level":
			case "message", "content", "text", "title":
				if _, ok := value.(string); !ok {
					return errUnexpectedFrame
				}
				display = true
			default:
				return errUnexpectedFrame
			}
		}
		if display {
			return nil
		}
	}
	return errUnexpectedFrame
}

// Apply the same notice rules while binding, checking policy, waiting for
// the user's echo and reading an active turn. Only the session driver can
// receive native tools, hooks and model fallback notifications.
func (h *Handle) consumeNotice(frame streamFrame, line []byte, user *userFrame) (bool, error) {
	switch frame.Type {
	case "control_request", "control_response", "control_cancel_request", "user", "assistant", "stream_event", "result", "rate_limit_event":
		return false, nil
	case "system":
		switch frame.Subtype {
		case "init", "model_refusal_fallback":
			return false, nil
		}
	}
	if frame.Type == "conversation_reset" && frame.SessionID != nil && !ValidSessionID(*frame.SessionID) {
		return false, errUnexpectedFrame
	}
	if !frame.rootControl(h.ref) || user != nil && (!frame.belongsToUser(user.UUID) || frame.UserUUID != "" && frame.UserUUID != user.UUID) {
		return true, nil
	}
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(line) != nil {
		return false, errUnexpectedFrame
	}
	return true, checkNotice(fields, h.ref, h.permissionMode)
}

func deferredResult(stop, tool any) error {
	if _, ok := stop.(string); stop != nil && !ok {
		return errUnexpectedFrame
	}
	if stop == "tool_deferred" {
		return errToolDeferred
	}
	if tool == nil {
		return nil
	}
	fields, _ := tool.(providerconfig.Fields)
	id, _ := fields["id"].(string)
	name, _ := fields["name"].(string)
	if _, ok := fields["input"].(providerconfig.Fields); !ok || !driver.SelectionValue(id) || !driver.SelectionValue(name) {
		return errUnexpectedFrame
	}
	return errToolDeferred
}
