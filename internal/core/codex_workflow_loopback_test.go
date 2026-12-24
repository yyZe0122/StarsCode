package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/core/testdata"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexWorkflowReplay(t *testing.T) {
	f := newCodexTaskFixture(t, nil)
	f.setup.ReplayWorkflow = true
	f.setBehavior(t, "workflow")
	runCodexWorkflow(t, f.codexCase, f.program, false)
	var supervisor testdata.Supervisor
	replies := codexReplies(t, f.codexCase)
	methods := f.methods(t)
	if len(replies) != len(codexWorkflowCalls) || countMethod(methods, "turn/start") != 1 || countMethod(methods, "unexpected-task-reply") != 0 {
		t.Fatalf("unexpected Codex exchanges: %d replies, methods %v", len(replies), methods)
	}
	for i, reply := range replies {
		if reply.ID != strconv.Itoa(i) {
			t.Fatalf("wrong RPC ID %s for %s", reply.ID, codexWorkflowCalls[i])
		}
		if err := acceptWorkflowOutput(&supervisor, i, codexHostReply(t, reply)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexWorkflowLoopback(t *testing.T) {
	exe, ok := os.LookupEnv("STARSCODE_TEST_CODEX_EXE")
	if !ok {
		t.Skip("set STARSCODE_TEST_CODEX_EXE to an absolute native Codex executable")
	}
	if !filepath.IsAbs(exe) {
		t.Fatal("STARSCODE_TEST_CODEX_EXE must be absolute")
	}
	// Production agentenv rejects credentials below the OS temp directory.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, "starscode-codex-loopback-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	f := &codexCase{config: filepath.Join(root, "config"), work: filepath.Join(root, "workspace")}
	for _, dir := range []string{f.config, f.work} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.log, err = diskSQLite(t, f.config)
	if err != nil {
		t.Fatal(err)
	}
	runCodexWorkflow(t, f, exe, true)
}

func runCodexWorkflow(t *testing.T, f *codexCase, exe string, live bool) {
	t.Helper()
	var children atomic.Int32
	want := driverSeedInput(1)
	planetProvider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, input string, _ providerapi.Message) {
		children.Add(1)
		checkPlanetRequest(t, input, want)
		writeSelectionReply(w, `{"outputs":[]}`)
	})
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"test/vendor/native","provider":{
		"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"vendor/native":{}}},
		"work":{"driver":"codex","executable":%q,"model_ids":["vendor/model"]}},
		"mcp":{"enabled":true},"chat":%s}`, planetProvider.URL, exe, schedulerChat(1, 2, 12, 0)))
	options := startOptions{listen: newTestListener().listen, log: f.log, idleFor: time.Hour}
	if live {
		prepareCodexLoopback(t, f)
	} else {
		options.codexPolicy = allowFixturePolicy
	}
	c, err := start(t.Context(), f.config, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	f.host = c
	// Only an exact successful item/completed echo acknowledges a private page.
	// Count receipts after Core accepts them, not when the tool is called.
	var receipts atomic.Int32
	bind := c.bindInteractions
	c.bindInteractions = func(call *scheduledCall, opts *driver.TurnOptions) {
		bind(call, opts)
		if !opts.Tasks.WorkflowStar {
			return
		}
		read := opts.Notebook
		opts.Notebook = func(ctx context.Context, args driver.NotebookArgs) (driver.NotebookResult, error) {
			page, err := read(ctx, args)
			if receive := page.Received; receive != nil {
				page.Received = func() error {
					if err := receive(); err != nil {
						return err
					}
					receipts.Add(1)
					return nil
				}
			}
			return page, err
		}
	}
	star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "read the draft")
	star.Binding = agentprofile.Binding{Driver: "codex", Model: "work/vendor/model"}
	planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
	ref := savePermissionGraph(t, c, driverSeedGraph(t, f.config, star, planet, 2))
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "start"})
	if err != nil {
		t.Fatalf("start Codex workflow: %v (%+v)", err, providerapi.FailureOf(err))
	}
	f.finish(t, run, completed)
	if receipts.Load() != 1 {
		t.Fatalf("got %d successful notebook receipts, want one", receipts.Load())
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	state := tree.state.workflow
	node := state.Nodes["planet"]
	if !state.Completed || state.TotalAttempts != 2 || children.Load() != 1 || node.Status != workflow.NodeCompleted ||
		node.RunID != run.RunID || !slices.Equal(node.Inputs, []workflow.Input{want}) {
		t.Fatalf("completed=%t attempts=%d calls=%d planet=%+v", state.Completed, state.TotalAttempts, children.Load(), node)
	}
}

func prepareCodexLoopback(t *testing.T, f *codexCase) {
	t.Helper()
	snapshot, err := providerconfig.LoadSnapshot(f.config)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := snapshot.OfficialInstance("codex", "work")
	if err != nil {
		t.Fatal(err)
	}
	// Let production create and verify the private directories and select the
	// version. Core repeats admission, probe, policy and handshake on startup.
	launch, err := agentenv.PrepareContext(t.Context(), instance, f.config, f.work, false)
	if err != nil {
		t.Fatalf("prepare isolated Codex: %v (%+v)", err, providerapi.FailureOf(err))
	}
	defer launch.Use.Release()
	if launch.LocalAuth || launch.AuthDir != filepath.Join(f.config, "platform", "v2", "auth", "codex", "work") ||
		!slices.Contains(launch.Env, "CODEX_HOME="+launch.AuthDir) || !slices.Contains(launch.Env, "HOME="+launch.AuthDir) {
		t.Fatal("expected an isolated Codex launch")
	}
	t.Logf("Codex CLI %s, synthetic Responses on loopback", launch.CodexVersion)
	model := &workflowResponses{t: t}
	server := httptest.NewServer(model)
	t.Cleanup(func() {
		server.Close()
		if model.requests != len(codexWorkflowCalls)+1 {
			t.Errorf("got %d Responses requests, want five tool calls and a final answer", model.requests)
		}
	})
	// Use no login, API key or inherited proxy. The same rejecting endpoint
	// catches any HTTP request outside the synthetic model conversation.
	env := fmt.Sprintf(`CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1
OPENAI_BASE_URL=%[1]s/v1
HTTP_PROXY=%[1]s
HTTPS_PROXY=%[1]s
ALL_PROXY=%[1]s
NO_PROXY=127.0.0.1
`, server.URL)
	config := fmt.Sprintf(`check_for_update_on_startup=false
analytics.enabled=false
feedback.enabled=false
features.plugins=false
features.apps=false
features.hooks=false
features.plugin_hooks=false
features.skip_host_skill_discovery=true
web_search="disabled"
notify=[]
openai_base_url="%[1]s/v1"
chatgpt_base_url="%[1]s/chatgpt"
model_provider="offline"

[model_providers.offline]
name="Offline"
wire_api="responses"
requires_openai_auth=false
supports_websockets=false
base_url="%[1]s/v1"
env_http_headers={"X-Offline"="HTTPS_PROXY"}
request_max_retries=0
stream_max_retries=0
`, server.URL)
	for name, text := range map[string]string{".env": env, "config.toml": config} {
		if err := os.WriteFile(filepath.Join(launch.AuthDir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

var codexWorkflowCalls = []string{"state", "requirements", "seed", "step", "complete"}

func acceptWorkflowOutput(s *testdata.Supervisor, i int, text string) error {
	switch codexWorkflowCalls[i] {
	case "state":
		var body struct{ Result, Error string }
		if json.Unmarshal([]byte(text), &body) != nil || body.Error != "" {
			return errors.New("invalid workflow state reply")
		}
		text = body.Result
	case "requirements":
		var page notebookPage
		if json.Unmarshal([]byte(text), &page) != nil || page.Section != "requirements" ||
			len(page.Items) != 1 || page.Items[0].Author != "user" || page.Items[0].Text != "start" {
			return errors.New("missing original user requirement in notebook reply")
		}
		return nil
	}
	if err := s.Advance(text); err != nil {
		return fmt.Errorf("unexpected workflow page after %s", codexWorkflowCalls[i])
	}
	return nil
}

type workflowResponses struct {
	t          *testing.T
	mu         sync.Mutex
	requests   int
	supervisor testdata.Supervisor
}

func (m *workflowResponses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.requests
	m.requests++
	var req struct {
		Model string
		Tools []struct{ Type, Name string }
		Input []struct {
			Type   string
			CallID string `json:"call_id"`
			Output string
		}
	}
	if i > len(codexWorkflowCalls) || r.Method != "POST" || r.RequestURI != "/v1/responses" ||
		r.Header.Get("Authorization") != "" || r.Header.Get("X-Offline") != "http://"+r.Host ||
		json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "vendor/model" || len(req.Input) == 0 {
		m.t.Errorf("unexpected loopback route, headers or model request at index %d", i)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if i == 0 {
		var registered []string
		for _, tool := range req.Tools {
			if tool.Type == "function" && (tool.Name == "task" || tool.Name == "task_notebook") {
				registered = append(registered, tool.Name)
			}
		}
		if !slices.Equal(registered, []string{"task", "task_notebook"}) {
			m.t.Errorf("unexpected registered workflow tools %v", registered)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	} else {
		last := req.Input[len(req.Input)-1]
		if last.Type != "function_call_output" || last.CallID != "call_"+codexWorkflowCalls[i-1] {
			m.t.Errorf("missing correlated tool output at request %d", i)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := acceptWorkflowOutput(&m.supervisor, i-1, last.Output); err != nil {
			m.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	var item map[string]any
	if i == len(codexWorkflowCalls) {
		item = map[string]any{"type": "message", "id": "msg_final", "role": "assistant", "phase": "final_answer",
			"content": []map[string]string{{"type": "output_text", "text": "done"}}}
	} else {
		name, args := "task", string(m.supervisor.Arguments)
		action := codexWorkflowCalls[i]
		switch action {
		case "state":
			args = `{"action":"state"}`
		case "requirements":
			name, args = "task_notebook", `{"action":"read","section":"requirements"}`
		default:
			if m.supervisor.Action != action {
				m.t.Errorf("expected %s after the last tool reply", action)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		item = map[string]any{"type": "function_call", "id": "fc_" + action, "call_id": "call_" + action, "name": name, "arguments": args}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	id := "resp_" + strconv.Itoa(i)
	for _, event := range []map[string]any{
		{"type": "response.created", "response": map[string]string{"id": id}},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": id, "output": []any{}}},
	} {
		data, _ := json.Marshal(event)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
	}
}
