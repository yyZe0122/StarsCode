package claude

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestDrawingMCPApproval(t *testing.T) {
	h := Handle{workspace: t.TempDir(), hostTools: driver.HostTools{GenerateImageRegistered: true}}
	policy := func(behavior string) error {
		return h.verifyPermissionRules(json.RawMessage(fmt.Sprintf(`{"subtype":"success","request_id":%q,"response":{"state":{
			"originalCwd":%q,"workspaceDirectories":[],"managedOnly":false,"rules":[
			{"behavior":"deny","rule":"Agent"},{"behavior":"deny","rule":"Workflow"},{"behavior":"deny","rule":"SendMessage"},
			{"behavior":%q,"rule":%q}]}}}`, permissionRulesID, h.workspace, behavior, hostGenerateImageTool)))
	}
	if policy("deny") == nil || policy("ask") != nil || !h.taskApprovalRequired[hostGenerateImageTool] {
		t.Fatal("drawing policy was not checked by exact registered tool")
	}
	defs := h.mcpTools()
	if len(defs) != 1 || defs[0]["name"] != "generate_image" || !allowedTool(hostGenerateImageTool, h.hostTools) ||
		allowedTool(hostTaskTool, h.hostTools) || string(defs[0]["inputSchema"].(json.RawMessage)) != driver.GenerateImageSchema {
		t.Fatal("invalid drawing MCP policy")
	}
	raw := json.RawMessage(`{"prompt":"sky"}`)
	approval, err := h.prepareInteraction(interactionJob{toolRequest: toolRequest{name: hostGenerateImageTool, input: raw}})
	if err != nil || approval.approval.Summary == "" || approval.approval.Effects != 0 {
		t.Fatal("drawing approval must not grant task, MCP or write effects", err)
	}
	fingerprint, _ := inputFingerprint(raw)
	for _, approved := range []bool{false, true} {
		turn := turnProjection{tools: map[string]*toolCall{"tool1": {name: hostGenerateImageTool, complete: true, fingerprint: fingerprint}}}
		state := turnInteractions{taskApproved: map[string]bool{"tool1": approved}}
		frame := streamFrame{RequestID: "r", receivedAt: time.Now(), handoffReady: true, taskPolicyReady: true,
			mcp: &mcpRequest{Method: mcpToolsCall, ID: json.RawMessage("1"),
				Params: json.RawMessage(`{"name":"generate_image","arguments":{"prompt":"sky"},"_meta":{"claudecode/toolUseId":"tool1"}}`)}}
		job, err := h.mcpInteraction(t.Context(), &turn, &state, frame)
		if err != nil || (job.task != nil) != approved || approved && (job.task.image == nil || job.task.image.Prompt != "sky") {
			t.Fatal("drawing approval mismatch", approved, err)
		}
		if _, err := h.mcpInteraction(t.Context(), &turn, &state, frame); err == nil {
			t.Fatal("replayed approval accepted")
		}
	}
}
