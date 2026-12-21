package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const ignoredRMCP = "Codex is ignoring 1 unrecognized configuration setting. Check for typos or deprecated settings.\n  user (PRIVATE/config.toml): `features.rmcp_client` is ignored."
const routeThreadID = "019c0000-0000-7000-8000-000000000009"

func fixtureVersion(mode string) string {
	if strings.HasPrefix(mode, "route-modern") {
		return "0.179.0-alpha.5.1"
	}
	return agentenv.CodexVersion
}

func fixtureFlags(route bool) map[string]any {
	flags := map[string]any{
		"multi_agent_v2": false, "tool_call_mcp_elicitation": !route, "default_mode_request_user_input": !route,
		"hooks": false, "plugins": false, "apps": false, "skip_host_skill_discovery": true,
	}
	if route {
		for _, name := range routeDisabledFeatures() {
			flags[name] = false
		}
	}
	return flags
}

func fixtureConfig(home, mode string, route bool) string {
	flags := fixtureFlags(route)
	flags["rmcp_client"] = true
	flags["future_setting"] = map[string]int{"other": 1}
	config := map[string]any{
		"sandbox_mode": "read-only", "check_for_update_on_startup": false, "analytics": map[string]bool{"enabled": false},
		"cli_auth_credentials_store": "file", "mcp_oauth_credentials_store": "file", "project_doc_max_bytes": 0,
		"agents": map[string]bool{"enabled": false}, "features": flags,
	}
	reply := map[string]any{"config": config}
	if route {
		state := filepath.Join(filepath.Dir(home), "state")
		config["sqlite_home"], config["log_dir"] = state, state
		config["history"], config["web_search"] = map[string]string{"persistence": "none"}, "disabled"
		config["tools"] = map[string]any{"web_search": nil}
		origin := map[string]any{"name": map[string]string{"type": "sessionFlags"}, "version": "flags"}
		origins := map[string]any{"tools.update_plan.enabled": origin, "tools.experimental_request_user_input.enabled": origin}
		tools := map[string]any{
			"update_plan":                     map[string]bool{"enabled": mode == "route-tool"},
			"experimental_request_user_input": map[string]bool{"enabled": false},
		}
		session := map[string]any{"name": origin["name"], "version": "flags", "config": map[string]any{"tools": tools}}
		user := map[string]any{"name": map[string]string{"type": "user"}, "version": "user",
			"config": map[string]any{"tools": map[string]any{"update_plan": map[string]bool{"enabled": true}}}}
		reply["origins"], reply["layers"] = origins, []any{session, user}
		switch mode {
		case "route-projected":
			config["tools"], reply["layers"] = tools, nil
		case "route-projected-on":
			config["tools"] = map[string]any{"experimental_request_user_input": map[string]bool{"enabled": true}}
		case "route-origin":
			origins["tools.update_plan.enabled"] = user
		case "route-incomplete":
			delete(origins, "tools.experimental_request_user_input.enabled")
		case "route-duplicate":
			reply["layers"] = []any{session, session}
		case "route-version":
			session["version"] = "other"
		case "route-disabled":
			session["disabledReason"] = "PRIVATE"
		}
	}
	switch mode {
	case "ordinary", "query-mcp":
		config["mcp_servers"] = map[string]any{"PRIVATE": map[string]bool{"enabled": true}}
	case "update":
		config["check_for_update_on_startup"] = true
	case "missing":
		delete(flags, "plugins")
	case "hook-alias":
		flags["codex_hooks"] = true
	case "route-modern-explicit":
		flags["config_tools"] = true
	}
	raw, _ := json.Marshal(reply)
	return string(raw)
}

func fixtureFeatureList(mode string, route bool) string {
	flags := fixtureFlags(route)
	if fixtureVersion(mode) != agentenv.CodexVersion && mode != "route-modern-missing" {
		flags["config_tools"] = mode == "route-modern-on"
	}
	switch mode {
	case "echo":
		flags["apps"] = true
	case "unrecognized":
		delete(flags, "skip_host_skill_discovery")
	case "route-shell":
		flags["shell_tool"] = true
	}
	var rows []map[string]any
	for name, enabled := range flags {
		rows = append(rows, map[string]any{"name": name, "enabled": enabled, "stage": "stable"})
	}
	rows = append(rows, map[string]any{"name": "future_feature", "enabled": []int{1}})
	raw, _ := json.Marshal(map[string]any{"data": rows, "nextCursor": nil})
	return string(raw)
}

func fixtureRouteThread(home, version string, raw json.RawMessage) string {
	var params providerconfig.Fields
	if params.UnmarshalJSON(raw) != nil || params["sandbox"] != "read-only" || params["approvalPolicy"] != "untrusted" ||
		params["ephemeral"] != true || params["dynamicTools"] != nil || params["environments"] == nil {
		os.Exit(2)
	}
	binding := map[string]any{"cwd": home, "model": "test", "modelProvider": "openai", "approvalPolicy": "untrusted", "approvalsReviewer": "user",
		"sandbox": map[string]any{"type": "readOnly", "networkAccess": false},
		"thread": map[string]any{"id": routeThreadID, "cwd": home, "model": "test", "modelProvider": "openai", "cliVersion": version,
			"ephemeral": true, "environments": []any{}, "status": map[string]string{"type": "idle"}}}
	reply, _ := json.Marshal(binding)
	return string(reply)
}

func fixtureRouteAnswer(out *json.Encoder, id json.RawMessage) {
	_ = out.Encode(rpcMessage{ID: id, Result: json.RawMessage(`{"turn":{"id":"turn","status":"inProgress"}}`)})
	for _, method := range []string{"item/completed", "rawResponse/completed", "turn/completed"} {
		params := map[string]any{"threadId": routeThreadID, "turnId": "turn"}
		if method == "item/completed" {
			params["item"] = map[string]string{"id": "answer", "type": "agentMessage", "text": `{"model":"test"}`}
		}
		if method == "turn/completed" {
			params["turn"] = map[string]string{"id": "turn", "status": "completed"}
		}
		_ = out.Encode(map[string]any{"method": method, "params": params})
	}
}

func configLaunch(t *testing.T, mode string) agentenv.Launch {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	return agentenv.Launch{Path: exe, Dir: home, AuthDir: home, LocalAuth: true, CodexFullAccess: true,
		CodexAuthStore: "file", CodexVersion: fixtureVersion(mode), CodexProvider: agentenv.CodexProvider{ID: "openai"},
		Env: []string{"STARSCODE_TEST_CODEX_QUOTA_HOME=" + home, "STARSCODE_TEST_CODEX_CASE=" + mode}}
}

func TestCodexConfigurationAdmission(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"ordinary", ""}, {"query", ""}, {"fallback", "config_fallback"}, {"stderr", "config_fallback"},
		{"query-mcp", "config_policy_conflict"}, {"managed", "config_policy_conflict"}, {"missing", "protocol_invalid"},
		{"update", "config_policy_conflict"}, {"hook-alias", "config_policy_conflict"},
		{"echo", "config_policy_conflict"}, {"unrecognized", "config_unverified"},
		{"route-ok", ""}, {"route-isolated", ""}, {"route-unknown", ""}, {"route-rejected", "rpc_rejected"}, {"route-fallback", "config_fallback"},
		{"route-modern-bound", "config_policy_conflict"}, {"route-bound-fallback", "config_fallback"},
		{"route-tool", "config_policy_conflict"}, {"route-shell", "config_policy_conflict"},
		{"route-projected", ""}, {"route-projected-on", "config_policy_conflict"}, {"route-origin", "config_unverified"},
		{"route-incomplete", "config_unverified"}, {"route-duplicate", "config_unverified"},
		{"route-version", "config_unverified"}, {"route-disabled", "config_unverified"},
		{"route-modern", ""}, {"route-modern-missing", "config_unverified"}, {"route-modern-on", "config_policy_conflict"},
		{"route-modern-explicit", "config_policy_conflict"}, {"route-modern-managed", "config_policy_conflict"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			launch := configLaunch(t, tc.mode)
			if tc.mode == "route-isolated" {
				launch.LocalAuth = false
				launch.ArgsPrefix = []string{"-c", `cli_auth_credentials_store="file"`}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var err error
			switch {
			case strings.HasPrefix(tc.mode, "route-"):
				var answer string
				answer, err = Route(ctx, launch, "test", "", "PRIVATE", promptlang.EN)
				if (answer == `{"model":"test"}`) != (tc.want == "") {
					t.Fatal("unexpected routing result", err)
				}
			case tc.mode == "ordinary":
				var rpc *transport
				rpc, err = startAppServer(ctx, launch, nil)
				if err == nil {
					err = rpc.shutdown(ctx).Err
				}
			case tc.mode == "query" || tc.mode == "managed":
				_, err = ReadAccount(ctx, launch)
			case tc.mode == "update":
				_, err = ReadRateLimits(ctx, launch, func([32]byte) bool { return false })
			default:
				_, _, err = DiscoverModels(ctx, launch)
			}
			trace, readErr := os.ReadFile(filepath.Join(launch.Dir, "calls"))
			calls := string(trace)
			if readErr != nil || strings.Count(calls, "launch\n") != 1 || (err != nil) != (tc.want != "") ||
				err != nil && (strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), launch.Dir)) {
				t.Fatalf("unexpected result %v, %v, methods %s", err, readErr, calls)
			}
			bound := tc.mode == "route-modern-bound" || tc.mode == "route-bound-fallback"
			if tc.want == "" || bound {
				checks := 1
				if strings.HasPrefix(tc.mode, "route-") {
					checks = 2
				}
				if strings.Count(calls, "experimentalFeature/list\n") != checks {
					t.Fatal("wrong number of effective feature checks", calls)
				}
			}
			if tc.want == "" {
				return
			}
			if strings.Contains(calls, "thread/start") != bound || strings.Contains(calls, "turn/start") ||
				!bound && tc.mode != "route-rejected" && strings.Contains(calls, "account/read") {
				t.Fatal("configuration failure reached account or thread", calls)
			}
			f := providerapi.FailureOf(err)
			if f == nil || f.Source != ID || f.Code != tc.want || tc.want == "rpc_rejected" && (f.RPCCode == nil || *f.RPCCode != -32001) {
				t.Fatalf("wrong failure %v, %+v", err, f)
			}
		})
	}
}

func TestCodexLocalIntegrationPolicy(t *testing.T) {
	launch := agentenv.Launch{LocalAuth: true}
	flags := providerconfig.Fields(fixtureFlags(false))
	config := providerconfig.Fields{"features": flags}
	for _, key := range []string{"hooks", "apps", "plugins", "skip_host_skill_discovery"} {
		value := flags[key].(bool)
		delete(flags, key)
		if checkConfigFields(config, launch) == nil {
			t.Fatal("missing required feature", key)
		}
		flags[key] = !value
		managed := providerconfig.Fields{"featureRequirements": providerconfig.Fields{key: !value}}
		if checkConfigFields(config, launch) != errConfigConflict || checkManagedFields(managed, launch) != errConfigConflict {
			t.Fatal("accepted a conflicting feature", key)
		}
		flags[key] = value
	}
	flags["codex_hooks"] = providerconfig.Fields{"enabled": false}
	if checkConfigFields(config, launch) != nil {
		t.Fatal("rejected a disabled alias or absent removed switch")
	}
	for key, raw := range map[string]any{
		"plugin_hooks": true, "codex_hooks": providerconfig.Fields{"enabled": false, "command": "PRIVATE"},
		"Hooks": false, "hooks": nil,
	} {
		bad := providerconfig.Fields(fixtureFlags(false))
		bad[key] = raw
		if checkConfigFields(providerconfig.Fields{"features": bad}, launch) == nil ||
			checkManagedFields(providerconfig.Fields{"featureRequirements": providerconfig.Fields{key: raw}}, launch) == nil {
			t.Fatal("accepted ambiguous or active hooks", key)
		}
	}
}

func TestCodexFallbackSignal(t *testing.T) {
	const marker = "configuration is unavailable; using default settings"
	for i := 0; i <= len(marker); i++ {
		hits := 0
		d := fallbackDetector{signal: func() { hits++ }}
		for _, s := range []string{"noise " + marker[:i], marker[i:] + " PRIVATE"} {
			if n, err := d.Write([]byte(s)); err != nil || n != len(s) {
				t.Fatal("did not drain stderr")
			}
		}
		if hits != 1 {
			t.Fatal("missed split fallback", i)
		}
		if n, _ := d.Write([]byte(marker)); n != len(marker) || hits != 1 {
			t.Fatal("did not keep draining after fallback")
		}
	}
	for _, summary := range []string{ignoredRMCP, "unknown future setting", "other: Invalid configuration; using defaults."} {
		raw, _ := json.Marshal(map[string]string{"summary": summary, "details": "Invalid configuration; using defaults."})
		if configWarning(raw) != nil {
			t.Fatal("used arbitrary details as classification")
		}
	}
}

func TestCodexRouteFailure(t *testing.T) {
	reply := routeReply{policy: threadPolicy{id: routeThreadID}, turn: "turn"}
	for _, tc := range []struct{ turn, want string }{{"turn", "turn_failed"}, {"other", "protocol_invalid"}} {
		params, _ := json.Marshal(map[string]any{"threadId": routeThreadID, "turn": map[string]string{"id": tc.turn, "status": "failed", "error": "PRIVATE"}})
		err := routeFailure(reply.observe(rpcMessage{Method: "turn/completed", Params: params}))
		if f := providerapi.FailureOf(err); f == nil || f.Code != tc.want || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("unexpected route failure for %s: %v", tc.turn, err)
		}
	}
	for _, code := range []string{"permission_denied", "version_mismatch", "rpc_permission", "rpc_rejected"} {
		f := providerapi.OfficialFailure(ID, code)
		private := errors.New("PRIVATE")
		err := routeFailure(errors.Join(private, providerapi.WithFailure(private, f)))
		if providerapi.FailureOf(err) != f || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("lost failure or exposed an internal message", code)
		}
	}
	for _, cause := range []error{driver.InvalidSelection, context.Canceled, context.DeadlineExceeded} {
		if !errors.Is(routeFailure(cause), cause) {
			t.Fatal("lost known outcome")
		}
	}
}
