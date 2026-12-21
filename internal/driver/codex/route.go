package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errRoute = providerapi.WithFailure(errors.New("Codex did not confirm an isolated, tool-free model selection"), providerapi.OfficialFailure(ID, "protocol_invalid"))

// Route uses a fresh app-server and an ephemeral root. In all pinned versions
// an explicit empty environments array disables executor access. Omitting the
// field would attach the local machine, even under a read-only sandbox.
func Route(ctx context.Context, launch agentenv.Launch, model, effort, prompt string, lang promptlang.Language, meter ...*driver.RouteUsage) (answer string, err error) {
	if !launch.EffortPermit.Allows(launch, ID, model, effort) {
		return "", driver.InvalidSelection
	}
	launch.CodexRoute, launch.CodexFullAccess = true, false
	state := filepath.Join(filepath.Dir(launch.Dir), "state")
	launch.ArgsPrefix = append(launch.ArgsPrefix,
		"-c", "sqlite_home="+strconv.Quote(state), "-c", "log_dir="+strconv.Quote(state),
		"-c", `history.persistence="none"`, "-c", `web_search="disabled"`,
		"-c", "suppress_unstable_features_warning=true",
		"-c", "tools.update_plan.enabled=false", "-c", "tools.experimental_request_user_input.enabled=false",
	)
	for _, name := range routeDisabledFeatures() {
		launch.ArgsPrefix = append(launch.ArgsPrefix, "-c", "features."+name+"=false")
	}
	// Built-in OpenAI ignores provider retry overrides. Never replace it
	// with an alias to change transport behavior.
	if id := launch.CodexProvider.ID; id != "openai" {
		launch.ArgsPrefix = append(launch.ArgsPrefix, "-c", "model_providers={"+strconv.Quote(id)+"={request_max_retries=0,stream_max_retries=0}}")
	}
	startup, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	rpc, err := startAppServer(startup, launch, nil)
	if err != nil {
		return "", routeFailure(err)
	}
	defer func() {
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if problem := reclaimError(rpc.shutdown(cleanup)); problem != nil {
			answer, err = "", errors.Join(err, providerapi.WithFailure(problem, providerapi.OfficialFailure(ID, "process_exit")))
		}
		if ctx.Err() != nil {
			answer, err = "", errors.Join(err, ctx.Err())
		}
	}()
	var account agentenv.Account
	if _, err := rpc.loginType(startup, &account); err != nil {
		return "", routeFailure(err)
	}
	if !launch.EffortPermit.Current(account) {
		return "", driver.InvalidSelection
	}
	thread, err := rpc.bindThread(startup, "", launch, model, nil, nil, lang)
	if err != nil {
		return "", routeFailure(err)
	}
	reply := routeReply{policy: rpc.policy}
	if err := rpc.checkFeatures(startup, launch, thread, reply.observeBeforeTurn); err != nil {
		return "", routeFailure(err)
	}
	if err := startup.Err(); err != nil {
		return "", err
	}
	cancel()
	params := map[string]any{
		"threadId": thread, "model": model, "environments": []any{},
		"input":        []inputText{{Type: "text", Text: prompt}},
		"outputSchema": json.RawMessage(`{"type":"object","properties":{"model":{"type":"string"}},"required":["model"],"additionalProperties":false}`),
	}
	if effort != "" {
		params["effort"] = effort
	}
	if len(meter) > 0 {
		reply.meter = meter[0]
	}
	request := rpcRequest{Method: "turn/start", Params: params, dispatch: func() error {
		if !launch.EffortPermit.Current(account) {
			return driver.InvalidSelection
		}
		if reply.meter != nil {
			reply.meter.Started, reply.meter.ModelID = time.Now().UTC(), model
		}
		return nil
	}}
	raw, err := rpc.callRequest(ctx, request, reply.observe, nil)
	var started struct {
		Turn routeTurn `json:"turn"`
	}
	if err != nil {
		return "", routeFailure(err)
	}
	if json.Unmarshal(raw, &started) != nil || !started.Turn.inProgress() || !reply.matches(started.Turn.ID) {
		return "", errRoute
	}
	for !reply.done {
		message, err := rpc.next(ctx)
		if err != nil {
			return "", routeFailure(err)
		}
		if message.ID != nil {
			return "", errRoute
		}
		if err := reply.observe(message); err != nil {
			return "", routeFailure(err)
		}
	}
	return reply.text, nil
}

// Preserve only proven public failures. In particular, never surface a
// private selection prompt or a backend error string.
func routeFailure(err error) error {
	if f := providerapi.FailureOf(err); f != nil {
		return providerapi.WithFailure(err, f)
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, driver.InvalidSelection, providerconfig.ConfigError} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	return providerapi.WithFailure(err, providerapi.OfficialFailure(ID, "driver_unknown"))
}

// Executor isolation does not cover hosted tools, plugins or subagents.
// Keep overrides and both effective/managed policy checks in sync.
// config_tools cannot be set via -c on all builds that report it. It
// defaults off and is verified separately in each resolved feature list.
func routeDisabledFeatures() []string {
	return []string{
		"shell_tool", "view_image", "shell_snapshot", "code_mode", "code_mode_only", "incremental_tools",
		"standalone_web_search", "image_generation", "browser_use", "computer_use",
		"memories", "goals", "request_permissions_tool", "send_message_to_user_async",
		"step_model_switching", "unbounded_connection_retries",
	}
}

func checkRouteConfig(fields providerconfig.Fields, launch agentenv.Launch) error {
	cfg, _ := fields["config"].(providerconfig.Fields)
	history, _ := cfg["history"].(providerconfig.Fields)
	web, _ := cfg["web_search"].(string)
	persist, _ := history["persistence"].(string)
	sqlite, _ := cfg["sqlite_home"].(string)
	logDir, _ := cfg["log_dir"].(string)
	if web == "" || persist == "" || sqlite == "" || logDir == "" ||
		hasConfigAlias(cfg, "web_search", "history", "sqlite_home", "log_dir", "tools") || hasConfigAlias(history, "persistence") {
		return errConfigEvidence
	}
	state := filepath.Join(filepath.Dir(launch.Dir), "state")
	if web != "disabled" || persist != "none" || !samePath(sqlite, state) || !samePath(logDir, state) {
		return errConfigConflict
	}
	if id := launch.CodexProvider.ID; id != "openai" {
		providers, _ := cfg["model_providers"].(providerconfig.Fields)
		provider, _ := providers[id].(providerconfig.Fields)
		for _, key := range []string{"request_max_retries", "stream_max_retries"} {
			number, _ := provider[key].(json.Number)
			retries, err := number.Int64()
			if err != nil || hasConfigAlias(provider, key) {
				return errConfigEvidence
			}
			if retries != 0 {
				return errConfigConflict
			}
		}
	}
	tools, ok := cfg["tools"].(providerconfig.Fields)
	if !ok && cfg["tools"] != nil {
		return errConfigEvidence
	}
	return checkRouteTools(fields, tools)
}

// ToolsV2 only projects web_search on some CLIs. For an omitted switch,
// require both the winning origin and its unique active session layer.
// Never infer the effective value from layer order or from the CLI alone.
func checkRouteTools(fields, tools providerconfig.Fields) error {
	var missing []string
	for _, key := range []string{"update_plan", "experimental_request_user_input"} {
		if hasConfigAlias(tools, key) {
			return errConfigEvidence
		}
		if _, present := tools[key]; !present {
			missing = append(missing, key)
		} else if err := checkToolDisabled(tools[key]); err != nil {
			return err
		}
	}
	if len(missing) == 0 {
		return nil
	}
	origins, _ := fields["origins"].(providerconfig.Fields)
	layers, _ := fields["layers"].([]any)
	var session providerconfig.Fields
	for _, raw := range layers {
		layer, _ := raw.(providerconfig.Fields)
		name, _ := layer["name"].(providerconfig.Fields)
		if name["type"] != "sessionFlags" {
			continue
		}
		if session != nil || layer["disabledReason"] != nil {
			return errConfigUnverified
		}
		session = layer
	}
	version, _ := session["version"].(string)
	config, _ := session["config"].(providerconfig.Fields)
	flags, _ := config["tools"].(providerconfig.Fields)
	if version == "" || hasConfigAlias(fields, "origins", "layers") || hasConfigAlias(config, "tools") {
		return errConfigUnverified
	}
	for _, key := range missing {
		path := "tools." + key + ".enabled"
		origin, _ := origins[path].(providerconfig.Fields)
		name, _ := origin["name"].(providerconfig.Fields)
		if name["type"] != "sessionFlags" || origin["version"] != version || hasConfigAlias(origins, path) || hasConfigAlias(flags, key) {
			return errConfigUnverified
		}
		if err := checkToolDisabled(flags[key]); err != nil {
			return err
		}
	}
	return nil
}

func checkToolDisabled(raw any) error {
	tool, _ := raw.(providerconfig.Fields)
	enabled, ok := tool["enabled"].(bool)
	if !ok || hasConfigAlias(tool, "enabled") {
		return errConfigUnverified
	}
	if enabled {
		return errConfigConflict
	}
	return nil
}

func checkRouteRequirements(raw json.RawMessage) error {
	var required struct {
		Web       []string `json:"allowedWebSearchModes"`
		Hooks     any      `json:"hooks"`
		SQLite    any      `json:"sqliteHome"`
		Log       any      `json:"logDir"`
		Telemetry any      `json:"otel"`
	}
	if json.Unmarshal(raw, &required) != nil {
		return errConfigEvidence
	}
	if !allowed(required.Web, "disabled") || required.Hooks != nil || required.SQLite != nil || required.Log != nil || required.Telemetry != nil {
		return errConfigConflict
	}
	return nil
}

func isolatedThread(raw json.RawMessage) bool {
	var reply struct {
		Thread struct {
			Environments []json.RawMessage `json:"environments"`
			Path         *string           `json:"path"`
			Forked       *string           `json:"forkedFromId"`
			Attached     *string           `json:"attachedToThreadId"`
			Turns        []json.RawMessage `json:"turns"`
		} `json:"thread"`
		Sources []string `json:"instructionSources"`
	}
	thread := &reply.Thread
	return json.Unmarshal(raw, &reply) == nil && thread.Environments != nil && len(thread.Environments) == 0 &&
		thread.Path == nil && thread.Forked == nil && thread.Attached == nil && len(thread.Turns) == 0 && len(reply.Sources) == 0
}

func routeBackground(m rpcMessage, threadID string) bool {
	switch m.Method {
	case "warning":
		// A thread can repeat ignored-setting notices after thread/start.
		// These carry no policy evidence. configWarning is handled at read time.
		var fields providerconfig.Fields
		return !m.serverRequest() && fields.UnmarshalJSON(m.Params) == nil && !hasConfigAlias(fields, "threadId") &&
			(fields["threadId"] == nil || threadID != "" && fields["threadId"] == threadID)
	case "account/updated":
		// Codex announces initial workspace routing for the same owner.
		// A login change has no such reason and invalidates this query.
		var event struct {
			Reason string `json:"reason"`
		}
		return json.Unmarshal(m.Params, &event) == nil && event.Reason == "workspaceRoutingReady"
	case rateLimitsUpdated: // Already merged by transport.received, independent of thread ownership.
		return true
	case "app/list/updated", "skills/changed", "remoteControl/status/changed", "deprecationNotice":
		return true
	}
	return false
}

type routeReply struct {
	meter                  *driver.RouteUsage
	total                  tokenCounts
	policy                 threadPolicy
	turn, item, text       string
	deltas                 strings.Builder
	done, responseComplete bool
}

// The raw and projected reasoning items have different summary formats.
// Never project or retain either for a routing request.
type routeItem struct {
	Type      string            `json:"type"`
	ID        string            `json:"id"`
	Text      string            `json:"text"`
	Phase     string            `json:"phase"`
	Status    string            `json:"status"`
	Role      string            `json:"role"`
	Questions []json.RawMessage `json:"questions"`
}

type routeTurn struct {
	turnState
	Error any         `json:"error"`
	Items []routeItem `json:"items"`
}

func (t routeTurn) inProgress() bool {
	return t.Status == "inProgress" && t.Error == nil && len(t.Items) == 0
}

// Notifications can precede the turn/start response. Bind once and require
// that the receipt, the final item and the terminal notification agree.
func (r *routeReply) matches(turn string) bool {
	if r.turn == "" {
		r.turn = turn
	}
	return validItemID(turn) && turn == r.turn
}

func (r *routeReply) observeBeforeTurn(m rpcMessage) error {
	if !routeBackground(m, r.policy.id) && m.Method != "thread/started" && m.Method != "thread/status/changed" &&
		m.Method != "thread/settings/updated" && m.Method != "thread/readState/changed" {
		return errRoute
	}
	return r.observe(m)
}

func (r *routeReply) observe(m rpcMessage) error {
	if routeBackground(m, r.policy.id) {
		return nil
	}
	var n struct {
		turnRef
		Thread threadBinding `json:"thread"`
		Turn   routeTurn     `json:"turn"`
		Item   routeItem     `json:"item"`
		Model  string        `json:"model"`
		ItemID string        `json:"itemId"`
		Delta  string        `json:"delta"`
		Status struct {
			Type  string   `json:"type"`
			Flags []string `json:"activeFlags"`
		} `json:"status"`
	}
	if json.Unmarshal(m.Params, &n) != nil {
		return errRoute
	}
	if m.Method == "thread/started" && n.Thread.ID == r.policy.id && n.Thread.Parent == "" &&
		n.Thread.Model == r.policy.model && n.Thread.ModelProvider == r.policy.provider &&
		samePath(n.Thread.Cwd, r.policy.cwd) && requiredFlag(n.Thread.Ephemeral, true) && isolatedThread(m.Params) {
		return nil
	}
	if n.ThreadID != r.policy.id || n.Model != "" && n.Model != r.policy.model {
		return errRoute
	}
	switch m.Method {
	case "thread/status/changed":
		if (n.Status.Type != "active" && n.Status.Type != "idle") || len(n.Status.Flags) != 0 {
			return errRoute
		}
		return nil
	case "thread/tokenUsage/updated":
		if r.meter == nil {
			return nil
		}
		var notice turnNotice
		if !r.matches(n.TurnID) || json.Unmarshal(m.Params, &notice) != nil {
			return errRoute
		}
		u, _, err := r.total.turnUsage(notice.TokenUsage, r.meter.Usage.Reported == 0)
		if err != nil {
			return errRoute
		}
		if u != nil {
			dst := &r.meter.Usage
			unsplit := dst.UnsplitPrompt() || u.UnsplitPrompt()
			*dst = r.total.usage(dst.Reported | u.Reported)
			if unsplit {
				dst.DiscardCacheRead()
			}
		}
		return nil
	case "thread/readState/changed", "thread/settings/updated":
		return nil // settings are checked by transport.received
	case "turn/started", "turn/completed":
		if !r.matches(n.Turn.ID) || r.done {
			return errRoute
		}
		if m.Method == "turn/completed" && n.Turn.Status == "failed" {
			return providerapi.WithFailure(errors.New("Codex model selection failed"), providerapi.OfficialFailure(ID, "turn_failed"))
		}
		if m.Method == "turn/completed" && n.Turn.Status == "interrupted" {
			return ErrInterrupted
		}
		if n.Turn.Error != nil {
			return errRoute
		}
		if m.Method == "turn/started" && n.Turn.inProgress() {
			return nil
		}
		if m.Method != "turn/completed" || n.Turn.Status != "completed" || r.text == "" || !r.responseComplete || len(n.Turn.Items) > 1 {
			return errRoute
		}
		for _, item := range n.Turn.Items {
			if item.Type != "agentMessage" || item.ID != r.item || item.Text != r.text || !routeFinal(item) {
				return errRoute
			}
		}
		r.done = true
		return nil
	}
	if r.done || !r.matches(n.TurnID) {
		return errRoute
	}
	switch m.Method {
	case "item/started", "item/completed":
		switch n.Item.Type {
		case "userMessage", "reasoning":
			return nil
		case "agentMessage":
			if !routeFinal(n.Item) || !r.message(n.Item.ID) {
				return errRoute
			}
			if m.Method == "item/completed" {
				r.text = n.Item.Text
				if r.text == "" || len(r.text) > 4096 || !strings.HasPrefix(r.text, r.deltas.String()) {
					return errRoute
				}
			}
			return nil
		}
	case "item/agentMessage/delta":
		if !r.message(n.ItemID) || r.deltas.Len()+len(n.Delta) > 4096 {
			return errRoute
		}
		r.deltas.WriteString(n.Delta)
		return nil
	case "rawResponseItem/completed":
		// Reject even calls that failed before producing a public tool item.
		if n.Item.Type == "reasoning" || n.Item.Type == "message" && routeFinal(n.Item) &&
			(n.Item.Role == "assistant" || n.Item.Role == "user" || n.Item.Role == "developer" || n.Item.Role == "system") {
			return nil
		}
	case "rawResponse/completed":
		if !r.responseComplete {
			r.responseComplete = true
			return nil
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/summaryPartAdded", "item/reasoning/textDelta",
		"model/verification", "model/safetyBuffering/updated", "turn/moderationMetadata":
		return nil
	}
	return errRoute
}

func (r *routeReply) message(id string) bool {
	if r.item == "" {
		r.item = id
	}
	return validItemID(id) && id == r.item && r.text == ""
}

func routeFinal(item routeItem) bool {
	return len(item.Questions) == 0 && (item.Phase == "" || item.Phase == "final_answer") &&
		(item.Status == "" || item.Status == "completed")
}
