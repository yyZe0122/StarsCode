package codex

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestDrawingDynamicRegistration(t *testing.T) {
	launch := agentenv.Launch{Dir: t.TempDir(), CodexFullAccess: true}
	for _, ref := range []string{"", "019c0000-0000-7000-8000-000000000001"} {
		reader, writer := io.Pipe()
		rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer},
			incoming: make(chan rpcRead, 1), writeSlot: make(chan struct{}, 1)}
		ctx, cancel := context.WithTimeout(t.Context(), startupWait)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer writer.Close()
			_, _ = rpc.bindThread(ctx, ref, launch, "model", dynamicTools(driver.HostTools{GenerateImageRegistered: true}, false, ""), nil, "")
		}()
		var req struct {
			Method string
			Params struct {
				DynamicTools   []struct{ Name string }
				ApprovalPolicy string
			}
		}
		err := json.NewDecoder(reader).Decode(&req)
		cancel()
		reader.Close()
		<-done
		defs := req.Params.DynamicTools
		if err != nil || req.Params.ApprovalPolicy != "never" ||
			ref == "" && (req.Method != "thread/start" || len(defs) != 1 || defs[0].Name != "generate_image") ||
			ref != "" && (req.Method != "thread/resume" || defs != nil) {
			t.Fatal("wrong start/resume dynamic registration or approval policy", err)
		}
	}
}

func TestDrawingDynamicCall(t *testing.T) {
	var definition struct {
		Name        string
		InputSchema json.RawMessage
	}
	if json.Unmarshal(dynamicTools(driver.HostTools{GenerateImageRegistered: true}, false, "")[0], &definition) != nil || definition.Name != "generate_image" ||
		string(definition.InputSchema) != driver.GenerateImageSchema {
		t.Fatal("invalid dynamic tool")
	}
	h := Handle{ref: "thread", generateImageRegistered: true}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}}
	msg := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","callId":"call","tool":"generate_image","arguments":{"prompt":"sky"}}`)}
	if _, err := h.interaction(&turn, msg, rpcID{}, driver.TaskHooks{}); err == nil {
		t.Fatal("missing item accepted")
	}
	item := itemNotice{ID: "call", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "generate_image"}}
	if err := turn.lifecycle(item, false); err != nil {
		t.Fatal(err)
	}
	req, err := h.interaction(&turn, msg, rpcID{}, driver.TaskHooks{})
	if err != nil || !req.verify() {
		t.Fatal("drawing without task registration failed", err)
	}
	opts := driver.TurnOptions{GenerateImage: func(_ context.Context, a driver.ImageArguments, _ func(context.Context) error) (providerapi.Usage, error) {
		if a.Prompt != "sky" || a.UseAttachment {
			t.Fatal("wrong arguments")
		}
		return providerapi.Usage{}, nil
	}}
	out, err := req.answer(t.Context(), opts)
	if err != nil || out.(driver.TaskResult).Text != driver.ImageGenerated {
		t.Fatal("wrong drawing result", err)
	}
	h.generateImageRegistered = false
	if _, err := h.interaction(&turn, msg, rpcID{}, driver.TaskHooks{}); err == nil {
		t.Fatal("unregistered tool accepted")
	}
}
