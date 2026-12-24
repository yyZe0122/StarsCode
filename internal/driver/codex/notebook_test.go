package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func TestCodexNotebookRegistration(t *testing.T) {
	for i := range 17 {
		star := i == 16
		host := driver.HostTools{NotebookRegistered: true, TaskRegistered: star || i%4 >= 1, ListModelsRegistered: i%4 >= 2,
			TaskBatchRegistered: i%4 == 3, GenerateImageRegistered: i&4 != 0, RecallRegistered: i&8 != 0}
		for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
			spec := driver.TurnSpec{PromptLanguage: lang, WorkflowStar: star, HostTools: host}
			tools := dynamicTools(host, star, lang)
			digest := ToolsSHA256For(host, star, lang)
			t.Logf("%v %v %s %s", star, host.Names(""), lang, digest)
			if got, err := (Binding{}).registrationDigest("", spec, tools); err != nil || got != digest {
				t.Fatal("missing or incorrect registration", err)
			}
			spec.PromptLanguage = promptlang.EN
			other := promptlang.EN
			if lang == other {
				other = promptlang.ZH
			}
			for _, prior := range []string{"", ToolsSHA256For(host, star, other), digest} {
				b := Binding{RegistrationLanguage: lang, PriorToolsSHA256: prior}
				got, err := b.registrationDigest("thread", spec, tools)
				if (err == nil) != (prior == digest) || err == nil && got != digest {
					t.Fatal("incorrect resume registration", prior, err)
				}
				if !star && (CheckRegistration(host, lang, prior) == nil) != (prior == digest) {
					t.Fatal("handoff registration disagrees with resume")
				}
			}
		}
	}
}

func TestCodexNotebookOwnershipAndReceipt(t *testing.T) {
	const args = `{"action":"write","section":"plan","expected_version":0,"text":"private argument"}`
	const page = `{"text":"private result"}`
	start := rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","tool":"task_notebook","arguments":` + args + `}}`)}
	call := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","callId":"one","tool":"task_notebook","arguments":` + args + `,"futureMetadata":{"agentId":"ignored","tool":"ignored"}}`)}
	h := Handle{ref: "thread", notebookRegistered: true}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}, emit: func(e driver.Event) { t.Error("dynamic tool emitted", e.Type) }}
	opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}}}
	for _, extra := range []string{`"agentId":"child",`, `"turnId":"foreign",`} {
		bad := start
		bad.Params = []byte("{" + extra + string(start.Params[1:]))
		if _, err := turn.project(bad); err == nil {
			t.Fatal("wrong item owner accepted")
		}
	}
	if _, err := turn.project(start); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"private argument", "changed"}, {"thread\"", "other\""}, {"turn\"", "other\""}, {"one", "foreign"}, {`"arguments":`, `"agentId":"child","arguments":`}, {`"arguments":`, `"namespace":"foreign","arguments":`}} {
		bad := call
		bad.Params = []byte(strings.Replace(string(call.Params), change[0], change[1], 1))
		if _, err := h.interaction(&turn, bad, rpcID{}, opts.Tasks); err == nil {
			t.Fatal("wrong ownership", change)
		}
	}
	h.notebookRegistered = false
	if _, err := h.interaction(&turn, call, rpcID{}, opts.Tasks); err == nil {
		t.Fatal("unregistered tool allowed")
	}
	h.notebookRegistered = true
	var called, received int
	opts.Notebook = func(_ context.Context, a driver.NotebookArgs) (driver.NotebookResult, error) {
		called++
		if a.Text != "private argument" || a.Section != "plan" {
			t.Error("wrong arguments")
		}
		return driver.NotebookResult{JSON: page, Received: func() error { received++; return nil }}, nil
	}
	runPrivateCodexTool(t, &h, &turn, call, opts, "task_notebook", page, page)
	if called != 1 || received != 1 {
		t.Fatal("unexpected receipt", called, received)
	}
}

func TestCodexWorkflowNotebookRequirements(t *testing.T) {
	const args = `{"action":"read","section":"requirements"}`
	const page = `{"section":"requirements","version":1,"items":[{"seq":1,"kind":"input","author":"user","text":"private goal","version":1}]}`
	const params = `{"threadId":"thread","turnId":"turn","callId":"one","namespace":null,"tool":"task_notebook","arguments":` + args + `,"supportedResultFormat":"structuredContent"}`
	h := Handle{ref: "thread", notebookRegistered: true, taskRegistered: true, workflowStar: true, permission: driver.Task}
	turn := turnProjection{threadID: h.ref, turnID: "turn", workflowStar: true, items: map[string]*projectedItem{}, emit: func(e driver.Event) { t.Error("private tool emitted", e.Type) }}
	start := rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","namespace":null,"tool":"task_notebook","arguments":` + args + `}}`)}
	if _, err := turn.project(start); err != nil {
		t.Fatal(err)
	}
	call := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(params)}
	opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}, WorkflowStar: true}}
	for _, change := range [][2]string{
		{`"structuredContent"`, `null`}, {`"structuredContent"`, `true`}, {`"structuredContent"`, `"StructuredContent"`},
		{"supportedResultFormat", "SupportedResultFormat"},
		{`"namespace":null`, `"supportedResultFormat":"structuredContent"`},
		{`"namespace":null`, `"agentId":"child"`}, {"requirements", "notes"},
	} {
		bad := call
		bad.Params = json.RawMessage(strings.Replace(params, change[0], change[1], 1))
		if _, err := h.interaction(&turn, bad, rpcID{}, opts.Tasks); err == nil {
			t.Fatal("accepted invalid private call", change)
		}
	}
	child := opts.Tasks
	child.Parent.TaskID = "child"
	if _, err := h.interaction(&turn, call, rpcID{}, child); err == nil {
		t.Fatal("accepted a child notebook call")
	}
	for _, fields := range []string{`"unknown":true`, `"futureMetadata":null,"namespace":null`, `"agentId":null,"futureMetadata":{"private":"ignored"}`} {
		extended := call
		extended.Params = json.RawMessage(strings.Replace(params, `"namespace":null`, fields, 1))
		if req, err := h.interaction(&turn, extended, rpcID{}, opts.Tasks); err != nil || req.task == nil {
			t.Fatal("rejected an unconsumed extension", fields, err)
		}
	}
	var called, received int
	opts.Notebook = func(_ context.Context, a driver.NotebookArgs) (driver.NotebookResult, error) {
		called++
		if a.Action != "read" || a.Section != "requirements" {
			t.Error("wrong arguments")
		}
		return driver.NotebookResult{JSON: page, Received: func() error { received++; return nil }}, nil
	}
	runPrivateCodexTool(t, &h, &turn, call, opts, "task_notebook", page, page)
	if called != 1 || received != 1 {
		t.Fatal("unexpected receipt", called, received)
	}
}

func TestCodexWorkflowDeliveryReceipt(t *testing.T) {
	const args = `{"action":"step","node_id":"doc","state_seq":"1"}`
	for _, mode := range []string{"missing", "mismatch", "full"} {
		h := Handle{ref: "thread", notebookRegistered: true, taskRegistered: true, workflowStar: true, permission: driver.Task}
		turn := turnProjection{threadID: h.ref, turnID: "turn", workflowStar: true, items: map[string]*projectedItem{}, emit: func(e driver.Event) { t.Error("private tool emitted", e.Type) }}
		start := rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","tool":"task","arguments":` + args + `}}`)}
		call := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","callId":"one","namespace":null,"tool":"task","arguments":` + args + `,"supportedResultFormat":"structuredContent","futureMetadata":"ignored"}`)}
		if _, err := turn.project(start); err != nil {
			t.Fatal(err)
		}
		result := driver.TaskResult{Text: `{"inline_artifacts":[{"text":"PRIVATE"}]}`}
		var received int
		result.TrackWorkflowDelivery(func() error { received++; return nil })
		opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1},
			WorkflowStar: true, Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
				return []driver.TaskResult{result}, nil
			}}}
		echo := result.Recall.JSON
		switch mode {
		case "missing":
			echo = ""
		case "mismatch":
			echo = echo[:len(echo)-1]
		}
		runPrivateCodexTool(t, &h, &turn, call, opts, "task", result.Recall.JSON, echo)
		if received != 0 && mode != "full" || received != 1 && mode == "full" {
			t.Fatal("wrong workflow receipt", mode, received)
		}
	}
}

func runPrivateCodexTool(t *testing.T, h *Handle, turn *turnProjection, call rpcMessage, opts driver.TurnOptions, tool, page, echo string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	h.rpc = &transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer}, incoming: make(chan rpcRead, 2), writeSlot: make(chan struct{}, 1)}
	jobs, answers, _ := startInteractionWorker(ctx, opts)
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- h.receiveTurn(ctx, turn, []rpcMessage{call}, jobs, answers, opts.Tasks)
	}()
	var reply struct {
		Result taskResponse
		Error  json.RawMessage
	}
	line, err := bufio.NewReader(reader).ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &reply) != nil || !reply.Result.Success || len(reply.Result.Content) != 1 || reply.Result.Content[0] != (inputText{Type: "inputText", Text: page}) {
		t.Fatal("wrong private page", err, string(reply.Error))
	}
	content := ""
	if echo != "" {
		content = fmt.Sprintf(`,"contentItems":[{"type":"inputText","text":%q}]`, echo)
	}
	h.rpc.incoming <- rpcRead{message: rpcMessage{Method: "item/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","tool":%q,"success":true,"status":"completed","futureMetadata":"ignored"%s}}`, tool, content))}}
	h.rpc.incoming <- rpcRead{message: rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"completed"}}`)}}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCodexNotebookFrameRoom(t *testing.T) {
	opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
		Notebook:        func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) { panic("not a tool call") },
		NotebookContext: func(_ context.Context, limit int) (string, error) { return strings.Repeat("中<\n", limit/5), nil }}
	for _, room := range []int{0, 1200, 20000} {
		input := strings.Repeat("x", maxRPCLine-200-room)
		p := turnStartParams{ThreadID: "thread", Input: [1]inputText{{Type: "text", Text: input}}}
		got, err := withNotebookInput(t.Context(), opts, p)
		raw, _ := json.Marshal(rpcRequest{ID: 1, Method: "turn/start", Params: got})
		text := got.(turnStartParams).Input[0].Text
		if err != nil || len(raw)+1 > maxRPCLine || !strings.HasSuffix(text, input) || (text == input) != (room == 0) {
			t.Fatal("overflow or changed input", room, err)
		}
	}
	image := turnInput{Type: "localImage", Path: "media.png"}
	for _, items := range [][]turnInput{{image}, {{Type: "text", Text: "question"}, image}} {
		got, err := withNotebookInput(t.Context(), opts, imageTurnStartParams{ThreadID: "thread", Input: items})
		if err != nil {
			t.Fatal(err)
		}
		blocks := got.(imageTurnStartParams).Input
		if len(blocks) != 2 || blocks[1] != image || !strings.Contains(blocks[0].Text, "task_notebook") ||
			len(items) == 2 && !strings.HasSuffix(blocks[0].Text, "question") {
			t.Fatal("lost text or image")
		}
	}
}
