package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errRoute = providerapi.WithFailure(errors.New("Claude Code did not confirm an isolated, tool-free model selection"), providerapi.OfficialFailure(ID, "protocol_invalid"))

// Route runs one non-persistent print request. The prompt is sent only
// after the verified CLI has reported its model catalog and hook policy.
func Route(ctx context.Context, launch agentenv.Launch, model, effort, prompt string, lang promptlang.Language, meter ...*driver.RouteUsage) (answer string, err error) {
	if !launch.EffortPermit.Allows(launch, ID, model, effort) {
		return "", driver.InvalidSelection
	}
	startup, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	launch.Env = append(launch.Env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"CLAUDE_CODE_SKIP_PROMPT_HISTORY=1", "CLAUDE_CODE_DISABLE_REPLAYED_THINKING_PROBE=1",
		"CLAUDE_CODE_NONSTREAMING_TIMEOUT_RETRIES=0",
		"CLAUDE_CODE_MAX_RETRIES=0", "CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1",
		"CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK=1", "CLAUDE_CODE_DISABLE_MODEL_ACCESS_FALLBACK=1",
		"CLAUDE_CODE_DEBUG_LOGS_DIR="+filepath.Join(filepath.Dir(launch.Dir), "state", "debug.log"))
	if !ValidModelID(model) {
		return "", driver.InvalidSelection
	}
	if err := probeVersion(startup, launch); err != nil {
		return "", err
	}
	ref := newSessionID()
	args := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--session-id=" + ref, "--no-session-persistence", "--max-turns", "1",
		"--safe-mode", "--setting-sources=", "--settings", `{"disableAllHooks":true}`,
		"--disable-slash-commands", "--strict-mcp-config", "--tools", "", "--disallowedTools", "*",
		"--permission-mode", "dontAsk", "--model", model,
		"--system-prompt", driver.ModelSelectionPrompt(lang),
	}
	args = withEffort(args, effort)
	if !launch.EffortPermit.Current(agentenv.Account{}) {
		return "", driver.InvalidSelection
	}
	p, _, err := startManaged(launchCommand(launch, args...))
	if err != nil {
		return "", err
	}
	p.ShutdownOnCancel(ctx)
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := failureCleanup(ctx)
		defer stop()
		if stopped := p.ShutdownContext(cleanup); stopped.Err != nil && err == nil {
			answer, err = "", errProcessExit
		}
		if cause := workError(ctx); cause != nil && (err == nil || errors.Is(err, errProcessExit)) {
			answer, err = "", cause
		}
	}()
	stopStartup := context.AfterFunc(startup, func() {
		cleanup, stop := failureCleanup(startup)
		defer stop()
		p.ShutdownContext(cleanup)
	})
	defer stopStartup()
	output := &io.LimitedReader{R: p.Stdout, N: maxProtocolLine + 1}
	query := routeQuery{ref: ref, cwd: launch.Dir, version: launch.ClaudeVersion, input: json.NewEncoder(p.Stdin), output: bufio.NewReaderSize(output, maxProtocolLine)}
	resolved, err := query.prepare(model)
	if (!stopStartup() || startup.Err() != nil) && (err == nil || errors.Is(err, errProcessExit)) {
		return "", context.Cause(startup)
	}
	if err != nil {
		return "", err
	}
	if !launch.EffortPermit.Current(query.account) {
		return "", driver.InvalidSelection
	}
	user := userFrame{Type: "user", SessionID: ref, UUID: newSessionID(), Message: userMessage{Role: "user", Content: prompt}}
	if len(meter) > 0 {
		query.meter = meter[0]
		query.meter.Started, query.meter.ModelID = time.Now().UTC(), resolved
	}
	if query.input.Encode(user) != nil || p.Stdin.Close() != nil {
		return "", errProcessExit
	}
	answer, err = query.readResult(model, resolved, user.UUID)
	if output.N <= 0 {
		return "", errRoute
	}
	if err != nil {
		return "", err
	}
	if _, err := p.WaitContext(ctx); err != nil {
		return "", errProcessExit
	}
	return answer, nil
}

type routeQuery struct {
	meter             *driver.RouteUsage
	account           agentenv.Account
	ref, cwd, version string
	input             *json.Encoder
	output            *bufio.Reader
}

func (q *routeQuery) read(user string) (providerconfig.Fields, error) {
	for {
		line, err := q.output.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			return nil, io.EOF
		}
		if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
			return nil, errProcessExit
		}
		var f providerconfig.Fields
		if err != nil || f.UnmarshalJSON(line) != nil || f["parent_tool_use_id"] != nil || f["agent_id"] != nil ||
			f["session_id"] != nil && f["session_id"] != q.ref || f["isReplay"] != nil && f["isReplay"] != false ||
			f["user_message_uuid"] != nil && (user == "" || f["user_message_uuid"] != user) {
			return nil, errRoute
		}
		if ids, present := f["user_message_uuids"]; present {
			list, _ := ids.([]any)
			if len(list) != 1 || user == "" || list[0] != user {
				return nil, errRoute
			}
		}
		kind := f["type"]
		if kind == "control_response" || kind == "assistant" || kind == "result" || kind == "system" && f["subtype"] == "init" {
			if f["error"] != nil || kind != "result" && f["is_error"] != nil && f["is_error"] != false {
				return nil, errRoute
			}
			return f, nil
		}
		if err := checkNotice(f, q.ref, "dontAsk"); err != nil {
			return nil, err
		}
	}
}

func (q *routeQuery) control(name string) (providerconfig.Fields, error) {
	if q.input.Encode(map[string]any{
		"type": "control_request", "request_id": name, "request": map[string]string{"subtype": name},
	}) != nil {
		return nil, errProcessExit
	}
	f, err := q.read("")
	if err == io.EOF {
		return nil, errProcessExit
	}
	if err != nil {
		return nil, err
	}
	reply, _ := f["response"].(providerconfig.Fields)
	data, ok := reply["response"].(providerconfig.Fields)
	if f["type"] != "control_response" || reply["request_id"] != name || reply["subtype"] != "success" || reply["error"] != nil || !ok {
		return nil, errRoute
	}
	return data, nil
}

func (q *routeQuery) prepare(model string) (string, error) {
	init, err := q.control("initialize")
	if err != nil {
		return "", err
	}
	if !matchesVersion(q.version, init["claude_code_version"]) {
		return "", providerapi.WithFailure(errRoute, providerapi.OfficialFailure(ID, "version_mismatch"))
	}
	account, _ := init["account"].(providerconfig.Fields)
	q.account = accountSummary(account)
	rows, ok := init["models"].([]any)
	if q.account.State == "signed_out" {
		return "", providerapi.WithFailure(errRoute, providerapi.OfficialFailure(ID, "not_authenticated"))
	}
	if account["apiProvider"] != "firstParty" || !ok {
		return "", errRoute
	}
	resolved := resolvedModel(model, rows)
	if resolved == "" {
		return "", errRoute
	}
	// Safe mode alone still permits administrator-installed hooks.
	listing, err := q.control("get_hooks_listing")
	if err != nil {
		return "", err
	}
	policy, _ := listing["policy"].(providerconfig.Fields)
	safe, _ := listing["safeMode"].(providerconfig.Fields)
	hooks, ok := listing["hooks"].([]any)
	if policy["allDisabled"] == false || safe["managedHooksStillApply"] == true {
		return "", errPermissionPolicy
	}
	if !ok || policy["policyUnreadable"] != nil || policy["allDisabled"] != true ||
		policy["policyHookCount"] != json.Number("0") || safe["managedHooksStillApply"] != false {
		return "", errRoute
	}
	for _, row := range hooks {
		hook, _ := row.(providerconfig.Fields)
		if hook["disabled"] != true {
			return "", errRoute
		}
	}
	return resolved, nil
}

// Resolve aliases from this process's own catalog. An ambiguous mapping
// cannot confirm a selection or identify the current context window.
func resolvedModel(model string, rows []any) string {
	var resolved string
	for _, value := range rows {
		row, _ := value.(providerconfig.Fields)
		if row["value"] == model && row["resolvedModel"] != nil {
			id, _ := row["resolvedModel"].(string)
			if !ValidModelID(id) || resolved != "" && resolved != id {
				return ""
			}
			resolved = id
		}
	}
	if resolved == "" {
		return model
	}
	return resolved
}

func (q *routeQuery) readResult(model, resolved, uuid string) (string, error) {
	var initialized bool
	var text strings.Builder
	for {
		f, err := q.read(uuid)
		if err == io.EOF {
			return "", errProcessExit
		}
		if err != nil {
			return "", err
		}
		if f["session_id"] != q.ref {
			return "", errRoute
		}
		switch f["type"] {
		case "system":
			cwd, _ := f["cwd"].(string)
			if initialized || !sameWorkspace(cwd, q.cwd) || f["model"] != model && f["model"] != resolved {
				return "", errRoute
			}
			if !matchesVersion(q.version, f["claude_code_version"]) {
				return "", providerapi.WithFailure(errRoute, providerapi.OfficialFailure(ID, "version_mismatch"))
			}
			if f["permissionMode"] != "dontAsk" || !emptyList(f["tools"]) || !emptyList(f["mcp_servers"]) || !emptyList(f["plugins"]) {
				return "", errPermissionPolicy
			}
			initialized = true
		case "assistant":
			message, _ := f["message"].(providerconfig.Fields)
			blocks, _ := message["content"].([]any)
			if !initialized || message["role"] != "assistant" || message["model"] != resolved || f["aborted"] == true || !noServerTools(message["usage"]) ||
				message["stop_reason"] != nil && message["stop_reason"] != "end_turn" || len(blocks) == 0 {
				return "", errRoute
			}
			for _, block := range blocks {
				b, _ := block.(providerconfig.Fields)
				switch b["type"] {
				case "text":
					part, ok := b["text"].(string)
					if !ok || text.Len()+len(part) > 4096 {
						return "", errRoute
					}
					text.WriteString(part)
				case "thinking", "redacted_thinking":
				default:
					return "", errRoute
				}
			}
		case "result":
			if q.meter != nil {
				var frame streamFrame
				if raw, e := json.Marshal(f); e == nil && json.Unmarshal(raw, &frame) == nil {
					if u, e := new(Handle).resultUsage(frame); e == nil && u != nil {
						q.meter.Usage = *u
					}
				}
			}
			failed, ok := f["is_error"].(bool)
			if !initialized || !ok {
				return "", errRoute
			}
			if err := deferredResult(f["stop_reason"], f["deferred_tool_use"]); err != nil {
				return "", err
			}
			if failed || f["api_error_status"] != nil {
				return "", providerapi.WithFailure(errRoute, providerapi.OfficialFailure(ID, "turn_failed"))
			}
			result, _ := f["result"].(string)
			models, _ := f["modelUsage"].(providerconfig.Fields)
			row, ok := models[resolved].(providerconfig.Fields)
			if text.Len() == 0 || result != text.String() || f["subtype"] != "success" || f["num_turns"] != json.Number("1") ||
				f["stop_reason"] != "end_turn" || f["terminal_reason"] != nil && f["terminal_reason"] != "completed" ||
				!emptyList(f["permission_denials"]) || len(models) != 1 || !ok || f["local_command"] != nil || !noServerTools(f["usage"]) ||
				row["webSearchRequests"] != nil && row["webSearchRequests"] != json.Number("0") {
				return "", errRoute
			}
			if _, err := q.read(uuid); err == nil {
				return "", errRoute
			} else if err != io.EOF {
				return "", err
			}
			return result, nil
		default:
			return "", errRoute
		}
	}
}

func noServerTools(value any) bool {
	usage, ok := value.(providerconfig.Fields)
	if !ok {
		return value == nil
	}
	server, ok := usage["server_tool_use"].(providerconfig.Fields)
	if !ok {
		return usage["server_tool_use"] == nil
	}
	return (server["web_search_requests"] == nil || server["web_search_requests"] == json.Number("0")) &&
		(server["web_fetch_requests"] == nil || server["web_fetch_requests"] == json.Number("0"))
}

func emptyList(value any) bool {
	list, ok := value.([]any)
	return ok && len(list) == 0
}
