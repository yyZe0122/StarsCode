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
)

var errRoute = errors.New("Claude Code did not confirm an isolated, tool-free model selection")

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
	if !ValidModelID(model) || probeVersion(startup, launch) != nil {
		return "", errRoute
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
		return "", errRoute
	}
	p.ShutdownOnCancel(ctx)
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := failureCleanup(ctx)
		defer stop()
		if p.ShutdownContext(cleanup).Err != nil || ctx.Err() != nil {
			answer, err = "", errRoute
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
	if err != nil || !stopStartup() || startup.Err() != nil {
		return "", errRoute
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
		return "", errRoute
	}
	answer, err = query.readResult(model, resolved, user.UUID)
	if err != nil || output.N <= 0 {
		return "", errRoute
	}
	if _, err := p.WaitContext(ctx); err != nil {
		return "", errRoute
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

func (q *routeQuery) read() (providerconfig.Fields, error) {
	for {
		line, err := q.output.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			return nil, io.EOF
		}
		var f providerconfig.Fields
		if err != nil || f.UnmarshalJSON(line) != nil || f["parent_tool_use_id"] != nil || f["agent_id"] != nil ||
			f["session_id"] != nil && f["session_id"] != q.ref || f["isReplay"] == true || f["error"] != nil {
			return nil, errRoute
		}
		if f["type"] == "keep_alive" || f["type"] == "system" && f["subtype"] == "status" &&
			(f["permissionMode"] == nil || f["permissionMode"] == "dontAsk") {
			continue
		}
		// Account notices can also surround the isolated control exchange.
		if f["type"] == "rate_limit_event" && f["session_id"] == q.ref && f["user_message_uuid"] == nil && rateAllowed(f) {
			continue
		}
		return f, nil
	}
}

func (q *routeQuery) control(name string) (providerconfig.Fields, error) {
	if q.input.Encode(map[string]any{
		"type": "control_request", "request_id": name, "request": map[string]string{"subtype": name},
	}) != nil {
		return nil, errRoute
	}
	f, err := q.read()
	reply, _ := f["response"].(providerconfig.Fields)
	data, ok := reply["response"].(providerconfig.Fields)
	if err != nil || f["type"] != "control_response" || reply["request_id"] != name || reply["subtype"] != "success" || !ok {
		return nil, errRoute
	}
	return data, nil
}

func (q *routeQuery) prepare(model string) (string, error) {
	init, err := q.control("initialize")
	account, _ := init["account"].(providerconfig.Fields)
	q.account = accountSummary(account)
	rows, ok := init["models"].([]any)
	if err != nil || !matchesVersion(q.version, init["claude_code_version"]) || account["apiProvider"] != "firstParty" || !ok {
		return "", errRoute
	}
	resolved := resolvedModel(model, rows)
	if resolved == "" {
		return "", errRoute
	}
	// Safe mode alone still permits administrator-installed hooks.
	listing, err := q.control("get_hooks_listing")
	policy, _ := listing["policy"].(providerconfig.Fields)
	safe, _ := listing["safeMode"].(providerconfig.Fields)
	hooks, ok := listing["hooks"].([]any)
	if err != nil || !ok || policy["policyUnreadable"] != nil || policy["allDisabled"] != true ||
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

func rateAllowed(frame providerconfig.Fields) bool {
	info, _ := frame["rate_limit_info"].(providerconfig.Fields)
	return info["status"] == "allowed" || info["status"] == "allowed_warning"
}

func (q *routeQuery) readResult(model, resolved, uuid string) (string, error) {
	var initialized bool
	var text strings.Builder
	for {
		f, err := q.read()
		if err != nil || f["session_id"] != q.ref || f["user_message_uuid"] != nil && f["user_message_uuid"] != uuid {
			return "", errRoute
		}
		switch f["type"] {
		case "system":
			cwd, _ := f["cwd"].(string)
			if initialized || f["subtype"] != "init" || !matchesVersion(q.version, f["claude_code_version"]) ||
				!sameWorkspace(cwd, q.cwd) || f["model"] != model && f["model"] != resolved ||
				f["permissionMode"] != "dontAsk" || !emptyList(f["tools"]) || !emptyList(f["mcp_servers"]) || !emptyList(f["plugins"]) {
				return "", errRoute
			}
			initialized = true
		case "rate_limit_event":
			if !rateAllowed(f) {
				return "", errRoute
			}
			continue
		case "assistant":
			message, _ := f["message"].(providerconfig.Fields)
			blocks, _ := message["content"].([]any)
			if !initialized || message["role"] != "assistant" || message["model"] != resolved || f["aborted"] == true ||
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
			result, _ := f["result"].(string)
			usage, _ := f["modelUsage"].(providerconfig.Fields)
			if text.Len() == 0 || result != text.String() || f["subtype"] != "success" || f["is_error"] != false || f["num_turns"] != json.Number("1") ||
				f["stop_reason"] != "end_turn" || f["terminal_reason"] != nil && f["terminal_reason"] != "completed" ||
				!emptyList(f["permission_denials"]) || len(usage) != 1 || usage[resolved] == nil || f["deferred_tool_use"] != nil {
				return "", errRoute
			}
			if _, err := q.read(); err != io.EOF {
				return "", errRoute
			}
			return result, nil
		default:
			return "", errRoute
		}
	}
}

func emptyList(value any) bool {
	list, ok := value.([]any)
	return ok && len(list) == 0
}
