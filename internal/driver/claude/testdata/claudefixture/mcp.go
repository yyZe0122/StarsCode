package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata"
)

func checkSDKRegistration(args []string, servers json.RawMessage) (bool, error) {
	index := slices.Index(args, "--mcp-config")
	if index < 0 && servers == nil {
		return false, nil
	}
	const config = `{"mcpServers":{"starscode":{"type":"sdk","name":"starscode","timeout":600000}}}`
	if index < 0 || index+1 == len(args) || args[index+1] != config || string(servers) != `["starscode"]` {
		return false, errors.New("fixture expected the same SDK MCP server in argv and initialize")
	}
	return true, nil
}

func sendMCP(outerID, method string, id, params any) error {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		message["id"] = id
	}
	if params != nil {
		message["params"] = params
	}
	return writeFrame(map[string]any{
		"type": "control_request", "request_id": outerID,
		"request": map[string]any{"subtype": "mcp_message", "server_name": "starscode", "message": message},
	})
}

func exchangeMCP(in *bufio.Reader, outerID, method string, id, params any) error {
	if err := sendMCP(outerID, method, id, params); err != nil {
		return err
	}
	frame, err := readInput(in)
	if err != nil {
		return err
	}
	if frame.Type != "control_response" || frame.Response.RequestID != outerID || frame.Response.Subtype != "success" {
		return errors.New("fixture expected an SDK MCP control response")
	}
	response := frame.Response.Response
	if method == "notifications/initialized" {
		if response == nil || len(response) != 0 {
			return errors.New("fixture expected an empty SDK MCP notification acknowledgment")
		}
	} else if len(response) != 1 || len(response["mcp_response"]) == 0 {
		return errors.New("fixture expected an inner MCP response")
	}
	return nil
}

// Like the SDK, report the fully qualified names actually discovered on
// this connection. A configured server alone does not imply task access.
func discoverTools(in *bufio.Reader, id string) ([]string, error) {
	const outer = "policy-mcp-list"
	if err := sendMCP(outer, "tools/list", id, nil); err != nil {
		return nil, err
	}
	frame, err := readInput(in)
	if err != nil {
		return nil, err
	}
	var reply struct {
		JSONRPC, ID string
		Result      struct {
			Tools []struct {
				Name, Description string
				Meta              map[string]bool `json:"_meta"`
			}
		}
	}
	if frame.Type != "control_response" || frame.Response.RequestID != outer || frame.Response.Subtype != "success" ||
		len(frame.Response.Response) != 1 || json.Unmarshal(frame.Response.Response["mcp_response"], &reply) != nil ||
		reply.JSONRPC != "2.0" || reply.ID != id || len(reply.Result.Tools) == 0 {
		return nil, errors.New("fixture expected an SDK MCP tool list")
	}
	var names []string
	for _, tool := range reply.Result.Tools {
		if (tool.Name != "task" && tool.Name != "task_batch" && tool.Name != "list_models" && tool.Name != "generate_image" && tool.Name != "recall_context" && tool.Name != "task_notebook") ||
			tool.Description == "" || !tool.Meta["anthropic/alwaysLoad"] {
			return nil, errors.New("invalid SDK MCP tool registration")
		}
		names = append(names, "mcp__starscode__"+tool.Name)
	}
	return names, nil
}

func runWorkflow(in *bufio.Reader, ref, input string) error {
	var supervisor testdata.Supervisor
	if err := supervisor.Advance(input); err != nil {
		return err
	}
	for supervisor.Action != "" {
		id := supervisor.Action
		tool := "toolu_" + id
		if err := assistant(ref, "", map[string]any{
			"type": "tool_use", "id": tool, "name": "mcp__starscode__task", "input": supervisor.Arguments,
		}); err != nil {
			return err
		}
		if err := sendMCP(id, "tools/call", id, map[string]any{
			"name": "task", "arguments": supervisor.Arguments, "_meta": map[string]string{"claudecode/toolUseId": tool},
		}); err != nil {
			return err
		}
		frame, err := readInput(in)
		if err != nil {
			return err
		}
		var reply struct {
			ID     string
			Result struct {
				Content []struct{ Type, Text string }
				IsError bool
			}
		}
		if frame.Type != "control_response" || frame.Response.RequestID != id || frame.Response.Subtype != "success" ||
			json.Unmarshal(frame.Response.Response["mcp_response"], &reply) != nil || reply.ID != id ||
			reply.Result.IsError || len(reply.Result.Content) != 1 || reply.Result.Content[0].Type != "text" {
			return errors.New("invalid workflow MCP response")
		}
		if err := supervisor.Advance(reply.Result.Content[0].Text); err != nil {
			return err
		}
		if err := turnFrame(ref, "", "user", toolResult(tool)); err != nil {
			return err
		}
	}
	return nil
}
