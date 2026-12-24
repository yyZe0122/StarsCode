package claude

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestClaudeTaskProjection(t *testing.T) {
	h := Handle{}
	const models = `{ "models": [] }`
	for _, tc := range []struct {
		result driver.TaskResult
		failed bool
		want   string
	}{
		{driver.TaskResult{Models: models}, false, models},
		{driver.TaskResult{Models: models, Err: errors.Join(errors.New("PRIVATE"), providerconfig.ConfigError)}, true,
			`{"error":"config_error","result":""}`},
		{driver.TaskResult{Err: driver.PermissionUnsupported}, true, `{"error":"permission_unsupported","result":""}`},
	} {
		raw, err := encodeFrame(h.taskReply("outer", json.RawMessage(`"17"`), tc.result))
		var wire struct {
			Response struct {
				ID       string `json:"request_id"`
				Response map[string]observedMCPReply
			}
		}
		if err != nil || json.Unmarshal(raw, &wire) != nil || wire.Response.ID != "outer" {
			t.Fatal("invalid control response", err)
		}
		reply := wire.Response.Response["mcp_response"]
		var data struct {
			IsError *bool
			Content []struct{ Type, Text string }
		}
		if string(reply.ID) != `"17"` || json.Unmarshal(reply.Result, &data) != nil || data.IsError == nil || *data.IsError != tc.failed ||
			len(data.Content) != 1 || data.Content[0].Type != "text" || data.Content[0].Text != tc.want {
			t.Fatalf("wrong MCP response for %s", tc.want)
		}
	}
}
