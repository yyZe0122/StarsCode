package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestCodexRecallRegistrationDigest(t *testing.T) {
	legacy := driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true}
	host := legacy
	host.RecallRegistered = true
	tools := dynamicTools(host, false, "")
	if len(tools) != 4 || !slices.EqualFunc(tools[:3], dynamicTools(legacy, false, ""), func(a, b json.RawMessage) bool { return string(a) == string(b) }) || ToolsSHA256(legacy, "") == ToolsSHA256(host, "") {
		t.Fatal("registration order or digest")
	}
	var def struct {
		Name, Description string
		InputSchema       json.RawMessage
	}
	if json.Unmarshal(tools[3], &def) != nil || def.Name != "recall_context" || def.Description != driver.RecallDescription || string(def.InputSchema) != driver.RecallSchema {
		t.Fatal("wrong recall tool definition")
	}
	spec := driver.TurnSpec{HostTools: driver.HostTools{RecallRegistered: true}}
	tools = dynamicTools(spec.HostTools, false, "")
	var binding Binding
	digest, err := binding.registrationDigest("", spec, tools)
	if err != nil || len(tools) != 1 || digest != ToolsSHA256(spec.HostTools, "") {
		t.Fatal("independent registration", err)
	}
	for _, prior := range []string{"", ToolsSHA256(legacy, ""), digest} {
		binding.PriorToolsSHA256 = prior
		got, err := binding.registrationDigest("thread", spec, tools)
		if (err == nil) != (prior == digest) || err == nil && got != prior {
			t.Fatal("resume registration drift", prior, err)
		}
	}
	binding.PriorToolsSHA256 = ""
	binding.ResumeHandoff = &Progress{TurnID: "turn", ToolsSHA256: digest}
	if _, err := binding.registrationDigest("thread", spec, tools); err != nil {
		t.Fatal(err)
	}
	binding.ResumeHandoff.ToolsSHA256 = ToolsSHA256(legacy, "")
	if _, err := binding.registrationDigest("thread", spec, tools); !errors.Is(err, driver.HandoffResumeUnverified) {
		t.Fatal("resume accepted wrong handoff tools", err)
	}
}

func recallMessage(id string, rpc int) rpcMessage {
	msg := rpcMessage{Method: taskCall, ID: json.RawMessage(fmt.Sprint(rpc))}
	msg.Params = json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","callId":%q,"tool":"recall_context","namespace":null,"arguments":{"keyword":%q}}`, id, "private-"+id))
	return msg
}

func recallNotice(id string, done bool, detail string) rpcMessage {
	method := "item/started"
	if done {
		method = "item/completed"
	}
	return rpcMessage{Method: method, Params: json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":%q,"tool":"recall_context"%s}}`, id, detail))}
}

func TestCodexRecallBinding(t *testing.T) {
	h := Handle{ref: "thread", recallRegistered: true}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}}
	msg := recallMessage("one", 1)
	if _, err := h.interaction(&turn, msg, rpcID{}, driver.TaskHooks{}); err == nil {
		t.Fatal("accepted missing item")
	}
	if _, err := turn.project(recallNotice("one", false, "")); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"thread\"", "other\""}, {"turn\"", "other\""}, {"one", "other"}, {"recall_context", "task"}, {"null", `"foreign"`}} {
		bad := msg
		bad.Params = []byte(strings.Replace(string(msg.Params), change[0], change[1], 1))
		if _, err := h.interaction(&turn, bad, rpcID{}, driver.TaskHooks{}); err == nil {
			t.Error("accepted mismatched request", change)
		}
	}
	h.recallRegistered = false
	if _, err := h.interaction(&turn, msg, rpcID{}, driver.TaskHooks{}); err == nil {
		t.Fatal("accepted old registration")
	}
}

func TestCodexRecallQueueAndEcho(t *testing.T) {
	for _, mode := range []string{"full", "mismatch", "missing", "failed", "no success", "duplicate call", "callback error"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			reader, writer := io.Pipe()
			defer reader.Close()
			rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer},
				incoming: make(chan rpcRead, 5), writeSlot: make(chan struct{}, 1)}
			h := Handle{ref: "thread", recallRegistered: true, rpc: &rpc}
			turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}, emit: func(e driver.Event) { t.Error("dynamic tool emitted event", e.Type) }}
			var received []string
			page := func(id string) string { return `{"items":[{"excerpt":"private reply-` + id + `"}]}` }
			opts := driver.TurnOptions{RecallContext: func(ctx context.Context, args driver.RecallArgs) (driver.RecallResult, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("missing recall deadline")
				}
				if mode == "callback error" {
					return driver.RecallResult{}, errors.New("private error")
				}
				id := strings.TrimPrefix(args.Keyword, "private-")
				return driver.RecallResult{JSON: page(id), Received: func() error { received = append(received, id); return nil }}, nil
			}}
			early := []rpcMessage{recallNotice("a", false, ""), recallNotice("b", false, ""), recallMessage("a", 1), recallMessage("b", 2)}
			if mode == "duplicate call" {
				early[3] = recallMessage("a", 2)
			}
			jobs, answers, _ := startInteractionWorker(ctx, opts)
			done := make(chan error, 1)
			go func() {
				defer writer.Close()
				done <- h.receiveTurn(ctx, &turn, early, jobs, answers, opts.Tasks)
			}()
			lines := bufio.NewReader(reader)
			for i, id := range []string{"a", "b"} {
				line, err := lines.ReadBytes('\n')
				if err != nil {
					t.Fatal(err, <-done)
				}
				if mode == "duplicate call" {
					if err := <-done; err == nil || !strings.Contains(string(line), `"error"`) || len(received) != 0 {
						t.Fatal("duplicate callback accepted", err)
					}
					return
				}
				var reply struct {
					ID     int
					Result taskResponse
				}
				if json.Unmarshal(line, &reply) != nil || reply.ID != i+1 || len(reply.Result.Content) != 1 {
					t.Fatal("misbound recall response")
				}
				if mode == "callback error" {
					if reply.Result.Success || strings.Contains(string(line), "private") {
						t.Fatal("leaking error")
					}
				} else if !reply.Result.Success || reply.Result.Content[0] != (inputText{Type: "inputText", Text: page(id)}) {
					t.Fatal("wrong private response")
				}
			}
			for _, id := range []string{"b", "a"} {
				echo := fmt.Sprintf(`,"status":"completed","success":true,"contentItems":[{"type":"inputText","text":%q}]`, page(id))
				detail := echo
				if id == "a" {
					switch mode {
					case "mismatch":
						detail = strings.Replace(echo, "reply-a", "reply-b", 1)
					case "missing":
						detail = ""
					case "failed":
						detail = strings.Replace(echo, "completed", "failed", 1)
					case "no success":
						detail = strings.Replace(echo, `"success":true,`, "", 1)
					}
				}
				rpc.incoming <- rpcRead{message: recallNotice(id, true, detail)}
				rpc.incoming <- rpcRead{message: recallNotice(id, true, echo)}
			}
			rpc.incoming <- rpcRead{message: rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"completed"}}`)}}
			want := []string{"b"}
			if mode == "full" {
				want = append(want, "a")
			}
			if mode == "callback error" {
				want = nil
			}
			if err := <-done; err != nil || !slices.Equal(received, want) {
				t.Fatal("wrong confirmation order", received, err)
			}
		})
	}
}
