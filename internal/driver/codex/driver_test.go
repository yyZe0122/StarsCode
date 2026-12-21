package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexBindThreadModel(t *testing.T) {
	const (
		thread   = "019c0000-0000-7000-8000-000000000001"
		model    = "vendor/nested/selected"
		provider = "custom"
		fallback = "default"
	)
	cwd := t.TempDir()
	for _, test := range []struct {
		name, ref, stored, localDefault string
		change                          func(*bindingResponse)
	}{
		{"local start", "", "", fallback, nil},
		{"local resume", thread, model, fallback, nil},
		{"local resume after model drift", thread, fallback, fallback, nil},
		{"local resume matching default", thread, model, model, nil},
		{"isolated start", "", "", "", nil},
		{"isolated resume", thread, model, "", nil},
		{"wrong model", thread, model, fallback, func(r *bindingResponse) { r.Model = fallback }},
		{"wrong sandbox", "", "", "", func(r *bindingResponse) { r.Sandbox.Type = "workspaceWrite" }},
		{"wrong approval", thread, model, fallback, func(r *bindingResponse) { r.ApprovalPolicy = "untrusted" }},
		{"wrong thread model", thread, model, fallback, func(r *bindingResponse) { r.Thread.Model = fallback }},
		{"wrong provider", thread, model, fallback, func(r *bindingResponse) { r.ModelProvider = "other" }},
		{"wrong thread provider", thread, model, fallback, func(r *bindingResponse) { r.Thread.ModelProvider = "other" }},
		{"isolated conflicting providers", thread, model, "", func(r *bindingResponse) { r.Thread.ModelProvider = "other" }},
		{"wrong thread version", thread, model, fallback, func(r *bindingResponse) { r.Thread.CLIVersion = "0.177.1" }},
		{"extra workspace root", thread, model, fallback, func(r *bindingResponse) { r.WorkspaceRoots = []string{cwd, t.TempDir()} }},
		{"wrong thread", thread, model, fallback, func(r *bindingResponse) { r.Thread.ID = "019c0000-0000-7000-8000-000000000002" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			launch := agentenv.Launch{Dir: cwd, LocalAuth: test.localDefault != "", CodexVersion: agentenv.CodexVersion, CodexFullAccess: true}
			if launch.LocalAuth {
				launch.CodexProvider.ID, launch.CodexVersion = provider, "0.177.4"
			}
			reader, writer := io.Pipe()
			defer reader.Close()
			rpc := transport{
				process:  &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer},
				incoming: make(chan rpcRead, 1), writeSlot: make(chan struct{}, 1),
			}
			ctx, cancel := context.WithTimeout(t.Context(), startupWait)
			defer cancel()
			var got string
			var bindErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer writer.Close()
				got, bindErr = rpc.bindThread(ctx, test.ref, launch, model, dynamicTools(driver.HostTools{TaskRegistered: true}, false, ""), nil, "")
			}()
			var request struct {
				ID     json.RawMessage
				Method string
				Params map[string]any
			}
			line, err := bufio.NewReader(reader).ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(line, &request); err != nil {
				t.Fatal(err)
			}
			p := request.Params
			method := "thread/resume"
			want := map[string]any{"threadId": thread, "excludeTurns": true}
			if test.ref == "" {
				method = "thread/start"
				var tools []any
				if err := json.Unmarshal(taskDefinitions(false), &tools); err != nil {
					t.Fatal(err)
				}
				want = map[string]any{"cwd": cwd, "model": model, "dynamicTools": tools}
			}
			want["sandbox"], want["approvalPolicy"], want["approvalsReviewer"] = "danger-full-access", "never", "user"
			if launch.LocalAuth {
				want["modelProvider"], want["model"] = provider, model
			}
			if request.Method != method || !reflect.DeepEqual(p, want) {
				t.Errorf("unexpected %s parameters: %v", request.Method, p)
			}

			// Without overrides a stale model persists. A provider alone resets it to the default.
			selected := test.stored
			if p["modelProvider"] == provider {
				selected = test.localDefault
			}
			if p["model"] == model && (!launch.LocalAuth || p["modelProvider"] == provider) {
				selected = model
			}
			reply := bindingResponse{
				Cwd: cwd, Model: selected, ModelProvider: provider, ApprovalPolicy: "never", ApprovalsReviewer: "user",
				Thread:  threadBinding{ID: thread, Cwd: cwd, Model: selected, ModelProvider: provider, CLIVersion: launch.CodexVersion, Ephemeral: new(false)},
				Sandbox: sandboxPolicy{Type: "dangerFullAccess"},
			}
			reply.Thread.Status.Type = "idle"
			if test.change != nil {
				test.change(&reply)
			}
			result, err := json.Marshal(reply)
			if err != nil {
				t.Fatal(err)
			}
			rpc.incoming <- rpcRead{message: rpcMessage{ID: request.ID, Result: result}}
			<-done
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if test.change != nil {
				if bindErr == nil || got != "" {
					t.Fatalf("accepted mismatched binding: %q, %v", got, bindErr)
				}
			} else if bindErr != nil || got != thread {
				t.Fatalf("bindThread = %q, %v", got, bindErr)
			} else if rpc.policy.model != model || rpc.policy.provider != provider {
				t.Fatal("lost the bound model or provider")
			}
		})
	}
}

func TestCodexThreadSettings(t *testing.T) {
	const thread = "019c0000-0000-7000-8000-000000000001"
	const other = "019c0000-0000-7000-8000-000000000002"
	cwd := t.TempDir()
	launch := agentenv.Launch{Dir: cwd, CodexVersion: agentenv.CodexVersion, CodexFullAccess: true}
	reply := bindingResponse{
		Cwd: cwd, Model: "model", ApprovalPolicy: "never", ApprovalsReviewer: "user",
		Thread:  threadBinding{ID: thread, Cwd: cwd, ModelProvider: "provider", CLIVersion: launch.CodexVersion, Ephemeral: new(false)},
		Sandbox: sandboxPolicy{Type: "dangerFullAccess"},
	}
	reply.Thread.Status.Type = "idle"
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, ref, stage, owner, model, provider string
		want                                     error
	}{
		{"open early model", "", "bind", thread, "other", "", driver.BindingMismatch},
		{"open early provider", "", "bind", thread, "", "other", driver.BindingMismatch},
		{"open early unrelated", "", "bind", other, "other", "other", nil},
		{"resume early model", thread, "bind", thread, "other", "", driver.BindingMismatch},
		{"open before start", "", "rules", thread, "", "other", driver.BindingMismatch},
		{"resume before start", thread, "rules", thread, "other", "", driver.BindingMismatch},
		{"resume optional fields", thread, "rules", thread, "", "", nil},
		{"open during turn", "", "turn", thread, "other", "", driver.BindingMismatch},
		{"resume during turn", thread, "turn", thread, "", "other", driver.BindingMismatch},
		{"matching", thread, "turn", thread, "model", "provider", nil},
		{"unrelated", "", "turn", other, "other", "other", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := map[string]any{"cwd": cwd, "approvalPolicy": "never", "approvalsReviewer": "user",
				"sandboxPolicy": reply.Sandbox, "display": []string{"future"}}
			if tc.model != "" {
				settings["model"] = tc.model
			}
			if tc.provider != "" {
				settings["modelProvider"] = tc.provider
			}
			params, err := json.Marshal(map[string]any{"threadId": tc.owner, "threadSettings": settings})
			if err != nil {
				t.Fatal(err)
			}
			update := rpcRead{message: rpcMessage{Method: "thread/settings/updated", Params: params}}
			rpc := &transport{
				process:  &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: new(handoffWriter)},
				incoming: make(chan rpcRead, 2), writeSlot: make(chan struct{}, 1),
			}
			h := Handle{rpc: rpc, ref: tc.ref, resuming: tc.ref != ""}
			if tc.stage == "bind" {
				rpc.incoming <- update
			}
			rpc.incoming <- rpcRead{message: rpcMessage{ID: json.RawMessage("1"), Result: raw}}
			h.ref, err = rpc.bindThread(t.Context(), tc.ref, launch, "model", nil, h.observeBeforeTurn, "")
			if tc.stage != "bind" && err != nil {
				t.Fatal(err)
			}
			switch tc.stage {
			case "rules":
				rpc.incoming <- update
				rpc.incoming <- rpcRead{message: rpcMessage{ID: json.RawMessage("2"), Result: json.RawMessage("{}")}}
				err = h.injectRules(t.Context(), driver.TurnOptions{})
			case "turn":
				err = h.handleTurnRead(t.Context(), &turnProjection{threadID: thread}, &turnInteractions{}, update, true)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("settings update: got %v, want %v", err, tc.want)
			}
			if tc.want != nil {
				if f := providerapi.FailureOf(err); f == nil || f.Code != "protocol_invalid" || f.Source != ID {
					t.Fatalf("missing Codex protocol failure: %v", err)
				}
			}
		})
	}
}

func TestCodexRouteSettingsRequireIdentityAndEmptyEnvironments(t *testing.T) {
	launch := agentenv.Launch{Dir: t.TempDir(), CodexRoute: true}
	launch.CodexProvider.ID = "openai"
	policy := newThreadPolicy("thread", launch, "model")
	for _, omit := range []string{"", "model", "modelProvider", "environments"} {
		settings := map[string]any{
			"cwd": launch.Dir, "approvalPolicy": "untrusted", "approvalsReviewer": "user",
			"sandboxPolicy": map[string]any{"type": "readOnly", "networkAccess": false},
			"model":         "model", "modelProvider": "openai", "environments": []string{},
		}
		delete(settings, omit)
		raw, err := json.Marshal(map[string]any{"threadId": policy.id, "threadSettings": settings})
		if err != nil {
			t.Fatal(err)
		}
		if err := policy.checkUpdate(raw); (omit == "" && err != nil) || (omit != "" && !errors.Is(err, errRoute)) {
			t.Fatalf("omitted %q, got %v", omit, err)
		}
	}
}

func TestCodexPermissionTierAndEffectivePolicy(t *testing.T) {
	for _, tc := range []struct {
		tier                                driver.PermissionTier
		instanceFull, requireApproval, full bool
	}{
		{"", true, false, true},
		{driver.TierWork, true, false, false},
		{driver.TierFull, true, false, true},
		{driver.TierFull, false, false, false},
		{driver.TierFull, true, true, false},
	} {
		launch := agentenv.Launch{CodexFullAccess: tc.instanceFull}
		spec := driver.TurnSpec{Selection: driver.Selection{PermissionTier: tc.tier}, RequireApproval: tc.requireApproval}
		launch.ApplyCodexPermission(spec)
		sandbox, approval := "workspace-write", "untrusted"
		if tc.full {
			sandbox, approval = "danger-full-access", "never"
		}
		if launch.CodexSandboxMode() != sandbox || launch.CodexApprovalPolicy() != approval {
			t.Errorf("%+v => %s %s", tc, launch.CodexSandboxMode(), launch.CodexApprovalPolicy())
		}
	}
	p := threadPolicy{cwd: t.TempDir(), approval: "untrusted"}
	work := sandboxPolicy{Type: "workspaceWrite", WritableRoots: []string{}, NetworkAccess: new(false), ExcludeTmpdirEnvVar: new(true), ExcludeSlashTmp: new(true)}
	if !p.matches("untrusted", "user", work) || p.matches("never", "user", work) ||
		p.matches("untrusted", "user", sandboxPolicy{Type: "dangerFullAccess"}) {
		t.Fatal("Work accepted a mismatched policy")
	}
	s := driver.Selection{Driver: ID, RequestedMode: driver.Agent, Mode: driver.Agent, Permission: driver.AllEffects, PermissionTier: driver.TierFull}
	s.PermissionRules = driver.PermissionRuleSummary{Restricted: true}
	if err := CheckSelection(s); err != driver.OfficialPermissionUnavailable {
		t.Fatal("local restrictions accepted", err)
	}
	s.PermissionTier = driver.TierPlan
	if err := CheckSelection(s); err != driver.StrictPlanUnsupported {
		t.Fatal("strict Plan accepted", err)
	}
}

func TestCodexAllowedApprovalPolicies(t *testing.T) {
	const granular = `{"granular":{"sandbox_approval":true,"rules":false,"skill_approval":true,"request_permissions":false,"mcp_elicitations":true}}`
	for _, test := range []struct {
		name, wire   string
		allow, error bool
	}{
		{"absent", `null`, true, false},
		{"empty", `[]`, true, false},
		{"mixed", `[` + granular + `,"untrusted"]`, true, false},
		{"only granular", `[` + granular + `]`, false, false},
		{"other strings", `["on-request","never"]`, false, false},
		{"unknown variant", `["untrusted","unknown"]`, false, true},
		{"null member", `["untrusted",null]`, false, true},
		{"incomplete granular", `["untrusted",{"granular":{"rules":false}}]`, false, true},
		{"wrong field type", `[{"granular":{"sandbox_approval":"true","rules":false,"skill_approval":true,"request_permissions":false,"mcp_elicitations":true}}]`, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var policies []json.RawMessage
			if err := json.Unmarshal([]byte(test.wire), &policies); err != nil {
				t.Fatal(err)
			}
			allowed, err := allowsApproval(policies, "untrusted")
			if allowed != test.allow || (err != nil) != test.error {
				t.Fatalf("allowsApproval(untrusted) = %v, %v", allowed, err)
			}
		})
	}
}

func TestCodexMCPApprovalRechecksBoundItem(t *testing.T) {
	target := mcpTarget{Server: "server", Tool: "tool", Environment: "local"}
	item := &projectedItem{kind: "mcpToolCall", started: true, mcp: target}
	turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{"item": item}}
	h := Handle{ref: turn.threadID, permission: driver.MCP}
	req, err := h.interaction(&turn, rpcMessage{Method: mcpApproval, Params: json.RawMessage(`{
		"threadId":"thread","turnId":"turn","environmentId":"local","serverName":"server","mode":"form",
		"requestedSchema":{"type":"object","properties":{}},
		"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"tool","codex_requires_user_input":false}
	}`)}, rpcID{}, driver.TaskHooks{})
	if err != nil || req.identity.item != "item" || !req.verify() {
		t.Fatalf("MCP approval did not bind to the live item: %v", err)
	}
	item.mcp.Environment = "other"
	if req.verify() {
		t.Fatal("verified MCP approval after the bound environment changed")
	}
	item.mcp = target
	item.finished = true
	turn.items["replacement"] = &projectedItem{kind: "mcpToolCall", started: true, mcp: target}
	if req.verify() {
		t.Fatal("verified MCP approval against a replacement item after the bound item completed")
	}
}
