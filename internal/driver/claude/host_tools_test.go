package claude

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func hostSpec(f fixture) driver.TurnSpec {
	spec := f.spec("")
	spec.Selection.Permission = driver.AllEffects
	spec.HostTools = driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true}
	return spec
}

func noHostCalls(t *testing.T) driver.TurnOptions {
	t.Helper()
	opts := noTaskDispatch(t)
	opts.Tasks.ListModels = func(context.Context, driver.ListModelsArguments) (string, error) {
		t.Error("unexpected directory access")
		return "", driver.PermissionUnsupported
	}
	opts.GenerateImage = func(context.Context, driver.ImageArguments, func(context.Context) error) (providerapi.Usage, error) {
		t.Error("unexpected image generation")
		return providerapi.Usage{}, driver.PermissionUnsupported
	}
	return opts
}

func TestClaudeHostToolsRequireExactRegistration(t *testing.T) {
	for _, mode := range []string{"missing-list-models", "missing-generate-image", "deny-list", "deny-image", "missing-list-hook", "missing-image-hook"} {
		t.Run(mode, func(t *testing.T) {
			f := scriptedFixture(t, fixtureAction{Init: mode}, finishTurn("completed"))
			spec := hostSpec(f)
			if mode == "deny-list" || mode == "deny-image" {
				name := hostListModelsTool
				if mode == "deny-image" {
					name = hostGenerateImageTool
				}
				withTaskRule(t, f, "turn-script", "deny", name, false)
				h, err := f.backend().Open(t.Context(), spec)
				requireFailure(t, h, err, errPermissionPolicy, "session binding")
				return
			}
			h := openHostFixture(t, f, spec)
			opts := noHostCalls(t)
			if mode == "missing-list-hook" {
				opts.Tasks.ListModels = nil
			}
			if mode == "missing-image-hook" {
				opts.GenerateImage = nil
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			if strings.HasSuffix(mode, "-hook") {
				checkTurnError(t, err, driver.PermissionUnsupported)
				if len(f.eventsOf(t, "input:user")) != 0 {
					t.Fatal("missing host callback reached user delivery")
				}
			} else {
				checkTurnError(t, err, errPermissionPolicy)
			}
		})
	}
}

func TestClaudeHostApprovalBoundToToolAndInput(t *testing.T) {
	for _, name := range []string{"list_models", "generate_image"} {
		for _, mode := range []string{"no approval", "denied", "changed input", "wrong tool", "wrong ID", "invalid arguments"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				full := hostMCPPrefix + name
				args := wireObject{"offset": 1}
				effects := driver.Task
				if name == "generate_image" {
					args = wireObject{"prompt": wireSentinel}
					effects = 0
				}
				if mode == "invalid arguments" {
					args["path"] = wireSentinel
				}
				actions := []fixtureAction{initPolicy(), toolUse("use", full, args)}
				approved := mode != "no approval" && mode != "invalid arguments"
				if approved {
					request := approveTask("permission", "use", args)
					request.Frame["request"].(wireObject)["tool_name"] = full
					actions = append(actions, request, fixtureAction{Reply: "permission"})
				}
				call := callTask("call", 7, "use", args)
				params := mcpMessage(call)["params"].(wireObject)
				params["name"] = name
				switch mode {
				case "changed input":
					params["arguments"] = wireObject{}
					if name == "generate_image" {
						params["arguments"] = wireObject{"prompt": "replaced"}
					}
				case "wrong tool":
					params["name"] = "task"
				case "wrong ID":
					params["_meta"] = wireObject{"claudecode/toolUseId": "other"}
				}
				f := scriptedFixture(t, append(actions, call, fixtureAction{Reply: "call"}, toolResult("use"), finishTurn("completed"))...)
				if mode != "invalid arguments" {
					withTaskRule(t, f, "turn-script", "ask", full, false)
				}
				h := openHostFixture(t, f, hostSpec(f))
				opts := noHostCalls(t)
				var approvals int
				opts.Approve = func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					approvals++
					if req.Effects != effects || strings.Contains(req.Summary, wireSentinel) {
						t.Error("wrong approval effect or leaked input")
					}
					if mode == "denied" {
						return driver.Deny, nil
					}
					return driver.Allow, nil
				}
				_, err := runWithBridge(h, t.Context(), turnInput, opts)
				if (approved && approvals != 1) || (!approved && approvals != 0) {
					t.Fatalf("approval count = %d", approvals)
				}
				switch mode {
				case "no approval", "denied", "invalid arguments":
					if err != nil {
						t.Fatal(err)
					}
					code := "permission_unsupported"
					if mode == "invalid arguments" {
						code = "invalid_selection"
					}
					f.taskReply(t, "call", "7", code)
				default:
					checkTurnError(t, err, errToolOwnership)
					checkNoNativeResponses(t, f, "call")
				}
			})
		}
	}
}

func TestClaudeHostDiscoveryListsAllSchemas(t *testing.T) {
	f := newFixture(t, "turn-task-discovery")
	h := openHostFixture(t, f, hostSpec(f))
	defer closeTree(t, h)
	reply := f.mcpReply(t, "policy-mcp-list", `"9007199254740993"`)
	var defs struct {
		Tools []struct {
			Name        string
			InputSchema json.RawMessage
		}
	}
	if json.Unmarshal(reply.Result, &defs) != nil || len(defs.Tools) != 3 {
		t.Fatal("expected three tools")
	}
	want := map[string]string{"task": driver.TaskSchema, "list_models": driver.ListModelsSchema, "generate_image": driver.GenerateImageSchema}
	for _, def := range defs.Tools {
		schema, err := json.Marshal(json.RawMessage(want[def.Name]))
		if err != nil || string(schema) != string(def.InputSchema) {
			t.Fatalf("wrong %s schema", def.Name)
		}
		delete(want, def.Name)
	}
}
