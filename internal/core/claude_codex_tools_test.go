package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const codexHostModel = "work/vendor/model"

func TestClaudeCodexDirectoryAndChildEffort(t *testing.T) {
	for _, parent := range []string{codex.ID, claude.ID} {
		t.Run(parent, func(t *testing.T) {
			f := newClaudeCase(t, nil)
			writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"test/vendor/native","provider":{
				"test":{"protocol":"openai-chat","options":{"baseURL":%q,"apiKey":"private-test-key"},"models":{"vendor/native":{}},"supported_efforts":{"vendor/native":["low"]}},
				"work":{"driver":"codex","executable":%q,"model_ids":["vendor/model"],"supported_efforts":{"vendor/model":["high"]}},
				"claude-main":{"driver":"claude","executable":%q,"model_ids":["alpha"],"supported_efforts":{"alpha":["max"]}}},
				"mcp":{"enabled":true},"chat":%s}`, f.url, f.program, f.executable, schedulerChat(1, 1, 4, 0)))
			const prompt = "child prompt"
			const root = "directory then dispatch"
			child, model, effort := claude.ID, claudeModel, "max"
			params := f.params(root, nil)
			if parent == codex.ID {
				params.Driver, params.Model = new(codex.ID), new(codexHostModel)
			} else {
				child, model, effort = codex.ID, codexHostModel, "high"
			}
			var calls []codexfixture.HostCall
			actions := []claudeAction{{Init: "default"}}
			for i, req := range []struct {
				name string
				args claudeFrame
			}{
				{"list_models", claudeFrame{}},
				{"task", claudeFrame{"prompt": prompt, "model": model + "/unlisted"}},
				{"task", claudeFrame{"prompt": prompt, "model": model, "effort": "low"}},
				{"task", claudeFrame{"prompt": prompt, "model": model, "effort": effort}},
			} {
				id := fmt.Sprint(i + 1)
				if parent == codex.ID {
					raw, _ := json.Marshal(req.args)
					call := fixtureTask(id, string(raw))
					call.Tool = req.name
					if i == 1 || i == 2 {
						call.Expect = "failure"
					}
					calls = append(calls, call)
				} else {
					actions = append(actions, claudeHostCall(req.name, "call-"+id, "use-"+id, i+1, req.args)...)
					actions = append(actions, claudeAction{Reply: "call-" + id})
				}
			}
			f.setup.HostTurns[root] = codexfixture.HostTurn{Calls: calls}
			f.setup.HostTurns[prompt] = codexfixture.HostTurn{Text: "child result"}
			f.setBehavior(t, "")
			f.script(t, append(actions, claudeText("child result"), claudeResult("completed"))...)
			c := f.open(t, f.log)
			peer := claudePeer(t, c)
			run := handoffStart(t, peer, "start", params)
			finishClaudeCase(t, c, peer, run, completed)
			admitted, _ := codexTaskRecords(t, f.codexTaskFixture, run)
			if len(admitted) != 1 || admitted[0].Binding.Effort == nil || *admitted[0].Binding.Effort != effort ||
				admitted[0].Binding.HostTools != (driver.HostTools{}) || admitted[0].Selection.Model != model ||
				admitted[0].Selection.Driver != child || len(f.requestsSeen()) != 0 {
				t.Fatalf("directory or rejected call admitted a child, or wrong child binding: %+v", admitted)
			}
			var header, leafHeader string
			for _, row := range f.trace(t) {
				if row.Method == "inject" {
					header = row.Header
				}
				if row.Method == "turn/start" && parent == claude.ID && (row.Text != prompt || row.Effort != effort) {
					t.Fatalf("wrong Codex child turn: %+v", row)
				}
			}
			leafHeader = *f.events(t, "initialize")[0].AppendSystemPrompt
			if parent == claude.ID {
				header, leafHeader = leafHeader, header
			} else {
				args := f.events(t, "session")[0].Args
				at := slices.Index(args, "--effort")
				if at < 0 || at+1 >= len(args) || args[at+1] != effort {
					t.Fatalf("wrong Claude child effort: %v", args)
				}
			}
			if !strings.Contains(header, "StarsCode main agent") || !strings.Contains(header, *params.Model) ||
				!strings.Contains(header, "list_models with the intended kind and worktree before choosing a model or effort") ||
				!strings.Contains(header, "Never inspect configuration files or credentials") ||
				!strings.Contains(leafHeader, "StarsCode subagent") || !strings.Contains(leafHeader, model) ||
				!strings.Contains(leafHeader, "cannot delegate") || strings.Contains(leafHeader, "list_models") ||
				strings.Contains(leafHeader, "generate_image") {
				t.Fatal("agent instructions do not describe this invocation's identity and tools")
			}
			var replies []string
			if parent == codex.ID {
				for _, row := range codexReplies(t, f.codexCase) {
					replies = append(replies, codexHostReply(t, row))
				}
			} else {
				for i, row := range f.decisions(t) {
					id := fmt.Sprint(i + 1)
					replies = append(replies, claudeHostReply(t, row, "call-"+id, id, i == 1 || i == 2))
				}
			}
			want, _ := json.Marshal(taskModelPage{Models: []taskModel{
				{Model: claudeModel, Driver: claude.ID, Efforts: []string{"max"}},
				{Model: "test/vendor/native", Driver: driver.NativeID, Efforts: []string{"low"}},
				{Model: codexHostModel, Driver: codex.ID, Efforts: []string{"high"}},
			}})
			if len(replies) != 4 || replies[0] != string(want) {
				t.Fatalf("unexpected directory or reply count: %v", replies)
			}
			for i, code := range []driver.SelectionError{driver.UnknownModel, driver.InvalidSelection} {
				var bad map[string]string
				if json.Unmarshal([]byte(replies[i+1]), &bad) != nil || bad["error"] != string(code) || bad["task_id"] != "" {
					t.Fatalf("wrong rejection: %s", replies[i+1])
				}
			}
			var receipt map[string]string
			if json.Unmarshal([]byte(replies[3]), &receipt) != nil || !reflect.DeepEqual(receipt, map[string]string{
				"task_id": admitted[0].TaskID, "model": model, "driver": child, "effort": effort, "result": "child result",
			}) {
				t.Fatalf("reply lost admitted selection: %v", receipt)
			}
		})
	}
}

func TestClaudeCodexDrawingWithoutTask(t *testing.T) {
	for _, name := range []string{codex.ID, claude.ID} {
		t.Run(name, func(t *testing.T) {
			f := newClaudeCase(t, nil)
			const root = "chat-only instruction"
			const prompt = "blue sky"
			var images atomic.Int32
			encoded := base64.StdEncoding.EncodeToString([]byte(generationWebP))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Model string
					Input []json.RawMessage
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "paint" || len(req.Input) != 1 ||
					!strings.Contains(string(req.Input[0]), prompt) || strings.Contains(string(req.Input[0]), root) {
					t.Error("wrong drawing target or input")
				}
				images.Add(1)
				fmt.Fprintf(w, `{"status":"completed","output":[{"type":"image_generation_call","status":"completed","result":%q}]}`, encoded)
			}))
			defer server.Close()
			writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"art/paint","models":{"image":"art/paint"},
				"provider":{"art":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"paint":{"imageOutput":true}}},
				"work":{"driver":"codex","executable":%q},"claude-main":{"driver":"claude","executable":%q,"permission_mode":"approval"}},
				"mcp":{"enabled":true},"chat":{"task":{"enabled":false},"compaction":{"enabled":false}}}`, server.URL, f.program, f.executable))
			params := f.params(root, nil)
			if name == codex.ID {
				params.Driver, params.Model = new(codex.ID), new(codexHostModel)
				call := fixtureTask("1", `{"prompt":"blue sky"}`)
				call.Tool = "generate_image"
				f.setup.HostTurns[root] = codexfixture.HostTurn{Calls: []codexfixture.HostCall{call}}
				f.setBehavior(t, "")
			} else {
				args := claudeFrame{"prompt": prompt}
				approve := claudeRequest("draw", "mcp__starscode__generate_image", args)
				approve[1].Frame["request"].(claudeFrame)["mcp_server"] = claudeFrame{"name": "starscode", "source": "sdk"}
				actions := append([]claudeAction{{Init: "default"}}, approve...)
				f.script(t, append(actions, claudeAction{Reply: "draw"}, claudeHostCall("generate_image", "call", "draw", 1, args)[1],
					claudeAction{Reply: "call"}, claudeResult("completed"))...)
			}
			c := f.open(t, f.log)
			peer, _ := dialClaudePeer(t, c, localipc.GroupCore, localipc.GroupMedia)
			run := handoffStart(t, peer, "start", params)
			other := claudePeer(t, c)
			if name == claude.ID {
				p := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
				detail := resultWire[localipc.InteractionResult](t, callWire(t, other, "get", localipc.GetInteraction, p), "get").Interaction
				if detail.Effects == nil || *detail.Effects != 0 || strings.Contains(detail.Summary, prompt) ||
					!strings.Contains(detail.Summary, "image") || images.Load() != 0 {
					t.Fatalf("drawing approval leaked input or granted unrelated effects: %+v", detail)
				}
				method, body := answerParams(p, "allow")
				resultWire[localipc.Empty](t, callWire(t, other, "answer", method, body), "answer")
				handoffWireError(t, callWire(t, peer, "repeat", method, body), "repeat", "interaction_not_pending")
			}
			finish := finishClaudeCase(t, c, peer, run, completed)
			rows := readTree(t, f.log, run.TreeID)
			start := claudeRecord[startRecord](t, rows[0])
			if start.Binding.HostTools != (driver.HostTools{GenerateImageRegistered: true, RecallRegistered: true, NotebookRegistered: true}) ||
				start.Selection.Permission&driver.Task != 0 || countMethod(eventKinds(rows), taskAdmitted) != 0 ||
				images.Load() != 1 || finish.Media == nil {
				t.Fatalf("wrong drawing permission, dispatch or output: %+v / %+v", start.Binding, finish)
			}
			got, err := c.TurnUsage(t.Context(), localipc.TurnUsageParams{Workspace: params.Workspace, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: rows[len(rows)-1].Seq})
			usage := got.TurnUsage.Rows
			if err != nil || len(usage) != 2 || got.TurnUsage.Summary.Calls != 2 || usage[0].Scope != "official" || usage[0].Selection.Driver != name ||
				usage[1].Scope != "auxiliary" || usage[1].Selection != nil || usage[1].Call.Purpose != "drawing" || usage[1].Call.ModelRef != "art/paint" {
				t.Fatalf("official and drawing usage: %+v %v", usage, err)
			}
			var reply map[string]string
			var header string
			if name == codex.ID {
				reply = taskReply(t, codexReplies(t, f.codexCase)[0])
				for _, row := range f.trace(t) {
					if row.Method == "inject" {
						header = row.Header
					}
				}
			} else {
				reply = claudeTaskReply(t, f.decisions(t)[1], "call", "1", false)
				header = *f.events(t, "initialize")[0].AppendSystemPrompt
			}
			if !strings.Contains(header, "generate_image") || !strings.Contains(header, "cannot delegate") ||
				strings.Contains(header, "list_models") || len(reply) != 1 || reply["result"] != driver.ImageGenerated {
				t.Fatalf("invalid drawing-only prompt or tool receipt: %v", reply)
			}
			for _, row := range rows {
				if strings.Contains(string(row.Payload), prompt) || strings.Contains(string(row.Payload), encoded) {
					t.Fatal("drawing data entered the common event log")
				}
			}
			params.SessionID = &run.TreeID
			handoffWireError(t, callWire(t, other, "without-media", "start_turn", params), "without-media", "permission_unsupported")
			if images.Load() != 1 || countMethod(eventKinds(readTree(t, f.log, run.TreeID)), runStarted) != 1 {
				t.Fatal("resumed a registered drawing tool without media_output")
			}
		})
	}
}

// An older UUID can prove Task permission but has no evidence that the
// directory or drawing tool was installed. Even a newly capable peer must
// not extend it, and replay must reject a later forged registration.
func TestClaudeCodexNoNewToolsOnOlderUUID(t *testing.T) {
	for _, name := range []string{codex.ID, claude.ID} {
		t.Run(name, func(t *testing.T) {
			f := newClaudeCase(t, nil)
			writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"art/paint","models":{"image":"art/paint"},
				"provider":{"art":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"paint":{"imageOutput":true}}},
				"work":{"driver":"codex","executable":%q},"claude-main":{"driver":"claude","executable":%q}},
				"mcp":{"enabled":true},"chat":%s}`, f.url, f.program, f.executable, schedulerChat(1, 1, 4, 0)))
			hot := f.open(t, f.log)
			peer := claudePeer(t, hot)
			params := f.params("seed", nil)
			if name == codex.ID {
				params.Driver, params.Model = new(codex.ID), new(codexHostModel)
			}
			first := handoffStart(t, peer, "seed", params)
			finishClaudeCase(t, hot, peer, first, completed)
			rows := readTree(t, f.log, first.TreeID)
			start := claudeRecord[startRecord](t, rows[0])
			initial := start.Binding.HostTools
			if initial != (driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true, RecallRegistered: true, NotebookRegistered: true}) {
				t.Fatalf("unexpected original tool set: %+v", initial)
			}
			if err := hot.Close(); err != nil {
				t.Fatal(err)
			}
			start.Binding.HostTools = driver.HostTools{}
			if name == codex.ID {
				if start.CodexToolsSHA256 != codex.ToolsSHA256(initial, start.PromptLanguage) || countMethod(eventKinds(rows), backendProgress) != 1 {
					t.Fatal("missing initial registration and completion evidence")
				}
				start.CodexToolsSHA256 = ""
				rows = slices.DeleteFunc(rows, func(r session.TreeEvent) bool { return r.Type == backendProgress })
			}
			rows[0] = claudeRow(t, runStarted, start)
			log := cloneClaudeTree(t, first.TreeID, rows)
			cold := f.open(t, log)
			peer, _ = dialClaudePeer(t, cold, localipc.GroupCore, localipc.GroupMedia)
			params.Input, params.SessionID = "resume", &first.TreeID
			next := handoffStart(t, peer, "resume", params)
			finishClaudeCase(t, cold, peer, next, completed)
			var header string
			if name == codex.ID {
				for _, row := range f.trace(t) {
					if row.Method == "thread/resume" && (row.DynamicTools != "" || row.Thread != start.Selection.BackendRef) {
						t.Fatal("resume sent new dynamic tools or replaced the thread")
					}
					if row.Method == "inject" {
						header = row.Header
					}
				}
			} else {
				claudeLaunchProfile(t, f, 1, "resume", start.Selection.BackendRef, true)
				header = *f.events(t, "initialize")[1].AppendSystemPrompt
				var list struct {
					MCP struct {
						Result struct{ Tools []struct{ Name string } }
					} `json:"mcp_response"`
				}
				for _, row := range f.events(t, "input:control_response") {
					if row.ResponseID == "policy-mcp-list" {
						if err := json.Unmarshal(row.Reply, &list); err != nil {
							t.Fatal(err)
						}
					}
				}
				if tools := list.MCP.Result.Tools; len(tools) != 1 || tools[0].Name != "task" {
					t.Fatalf("new SDK tools on old session: %v", tools)
				}
			}
			if strings.Contains(header, "task_notebook") || strings.Contains(header, "task_batch") || strings.Contains(header, "list_models") || strings.Contains(header, "generate_image") || strings.Contains(header, "recall_context") || !strings.Contains(header, "task to delegate") {
				t.Fatal("prompt advertised a tool that the original UUID did not provide")
			}
			rows = readTree(t, log, first.TreeID)
			i := slices.IndexFunc(rows[1:], func(row session.TreeEvent) bool { return row.Type == runStarted }) + 1
			if i == 0 {
				t.Fatal("missing committed resume")
			}
			resume := claudeRecord[startRecord](t, rows[i])
			if resume.CodexToolsSHA256 != "" || slices.Contains(eventKinds(rows), backendProgress) {
				t.Fatal("ordinary continuation manufactured missing registration evidence")
			}
			if resume.Selection.BackendRef != start.Selection.BackendRef || resume.Binding.HostTools != (driver.HostTools{}) || resume.Binding.Drawing.Allowed {
				t.Fatal("resume silently granted new tools")
			}
			if err := cold.Close(); err != nil {
				t.Fatal(err)
			}
			resume.Binding.HostTools = initial
			rows[i] = claudeRow(t, runStarted, resume)
			corrupt := f.open(t, cloneClaudeTree(t, first.TreeID, rows))
			_, err := corrupt.Status(localipc.RunParams(next))
			requireCode(t, err, errStorage)
		})
	}
}
