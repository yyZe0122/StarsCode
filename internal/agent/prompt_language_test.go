package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func requirePromptParts(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(got, part) {
			t.Errorf("missing %q in %q", part, got)
		}
	}
}

func TestNativePromptLanguageConcurrentDirectChildren(t *testing.T) {
	const summary = "摘要 / earlier conversation"
	const original = "Keep 原文"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Hold both root requests open together, then create children on the shared engine.
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	check := func(req providerapi.CompletionRequest, lang promptlang.Language, child bool) {
		for _, def := range req.Tools {
			if hasHan(def.Description) != (lang == promptlang.ZH) {
				t.Errorf("%s got %s description %q", lang, def.Name, def.Description)
			}
		}
		stable, dynamic := req.Messages[0].Content, req.Messages[1].Content
		requirePromptParts(t, stable, lang.Text("你是 StarsCode", "You are StarsCode"), providerconfig.RulesPreamble(lang, nil),
			lang.Text("# Agent 规则", "# Agent rules"), original, lang.Text("可用技能", "Available skills"), "inspect: "+original)
		if child {
			requirePromptParts(t, dynamic, lang.Text("职责：explore", "Role: explore"), lang.Text("plan 模式只读", "Plan mode is read-only"),
				lang.Text("StarsCode 子代理", "StarsCode subagent"), lang.Text("不能委派", "cannot delegate"))
			for _, tool := range req.Tools {
				switch tool.Name {
				case "task", "write", "edit", "shell", "mcp_demo":
					t.Errorf("explore got %s", tool.Name)
				}
			}
		} else {
			requirePromptParts(t, dynamic, lang.Text("StarsCode 主代理", "StarsCode main agent"), lang.Text("直接执行", "execute directly"), "independent=true")
		}
	}
	engine, first := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(ctx context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		m := req.Messages
		last := m[len(m)-1]
		if last.Role == providerapi.RoleTool {
			return respond(h, last.Content)
		}
		lang := promptlang.Language(strings.TrimPrefix(last.Content, "Template 原文 "))
		check(req, lang, false)
		start := lang.Text("请使用技能 inspect：", "Use skill inspect:") + "\n" + original + "\n\n"
		if len(m) != 8 || m[2].Content != lang.Text("此前的对话摘要：\n", "Earlier conversation summary:\n")+summary ||
			!strings.Contains(m[3].Content, lang.Text("请继续摘要", "Continue the current task")) || m[4].Content != original ||
			m[5].Content != start+"用户  argument" || m[6].Content != start+"Inbox 原文" || last.Content != "Template 原文 "+string(lang) {
			t.Errorf("unexpected history or input %v", m)
		}
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"kind":"explore","prompt":"child 原文 ` + string(lang) + `"}`})
	}}))
	second, err := engine.NewSession(ctx, session.Agent, "")
	if err != nil {
		t.Fatal(err)
	}
	engine.Config.MaxIterations, engine.Config.Skills = 3, nil
	engine.Config.Commands = map[string]providerconfig.ChatCommandConfig{"cmd": {Template: "Template 原文 $ARGUMENTS"}}
	writePromptFixture(t, filepath.Join(engine.ConfigDir, "AGENTS.md"), "<!-- starscode:defaults -->\n"+original)
	writePromptSkill(t, filepath.Join(engine.ConfigDir, "skills"), "inspect", original, original)
	enableChildModel(engine, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		in := req.Messages[len(req.Messages)-1].Content
		check(req, promptlang.Language(strings.TrimPrefix(in, "child 原文 ")), true)
		return respond(h, in)
	}})
	done := make(chan struct{}, 2)
	for lang, s := range map[promptlang.Language]session.Session{promptlang.ZH: first, promptlang.EN: second} {
		seedCompactionSummary(t, engine, s, summary, nil)
		appendTestMessage(t, engine, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: original})
		go func() {
			defer func() { done <- struct{}{} }()
			inbox := make(chan string, 2)
			inbox <- "/inspect Inbox 原文"
			inbox <- "/cmd " + string(lang)
			out, err := engine.Run(ctx, s.ID, "/inspect 用户  argument", RunOptions{PromptLanguage: lang, Inbox: inbox})
			var result map[string]string
			if err != nil || json.Unmarshal([]byte(out), &result) != nil || result["result"] != "child 原文 "+string(lang) || result["task_id"] == "" {
				t.Errorf("%s direct child result %s, %v", lang, out, err)
			}
		}()
	}
	for range 2 {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	}
	close(release)
	<-done
	<-done
}

func TestNativePromptLanguageSkillBudget(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	e.Config.Skills = nil
	writePromptSkill(t, filepath.Join(e.ConfigDir, "skills"), "review", strings.Repeat("描述 description ", 24), "BODY")
	catalog, _ := e.Skills(s.Workspace)
	const notice = "\n\n可用 skills_list 和 skill_view 查看更多技能。\n"
	budget := contextpack.EstimateText(notice)
	if skillPrompt(promptlang.ZH, catalog, budget) != notice || skillPrompt(promptlang.ZH, catalog, budget-1) != "" {
		t.Fatal("skill omission notice did not honor the translated token budget")
	}
}

func TestNativePromptLanguageHostedRules(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		t.Run(string(lang), func(t *testing.T) {
			e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == providerapi.RoleUser {
					return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"host child"}`})
				}
				return respond(h, toolResultBody(t, last)["result"])
			}}))
			e.Config.MaxIterations = 3
			enableChildModel(e, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				requirePromptParts(t, req.Messages[0].Content, providerconfig.RulesPreamble(lang, nil), "Rule 原文")
				requirePromptParts(t, req.Messages[1].Content, lang.Text("StarsCode 子代理", "StarsCode subagent"))
				if req.Messages[2].Content == "isolated" {
					requirePromptParts(t, req.Messages[1].Content, lang.Text("Shell 和 MCP 不可用", "Shell and MCP are unavailable"))
					for _, tool := range req.Tools {
						if tool.Name == "shell" || tool.Name == "mcp_demo" {
							t.Errorf("isolated child got %s", tool.Name)
						}
					}
				}
				return respond(h, "原样 reply")
			}})
			e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {}}
			writePromptFixture(t, filepath.Join(e.ConfigDir, "AGENTS.md"), "Rule 原文")
			turn := driver.TurnOptions{PromptLanguage: lang, TaskStarted: func(summary driver.RuleSummary) (driver.RuleReceipt, error) {
				return func(hash string) error {
					if hash != summary.SHA256 {
						t.Errorf("receipt mismatch %s, %+v", hash, summary)
					}
					return nil
				}, nil
			}}
			node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: session.NewID()}, ParentTaskID: root.ID, Workspace: root.Workspace, Budget: driver.TaskBudget{Duration: time.Minute}}
			dispatch := func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
				node.Selection = selectHostedNativeFixture(t, e, root, work[0])
				node.Selection.BackendRef = node.TaskID
				out, err := work[0].Run(ctx, node, turn)
				return []driver.TaskResult{{Node: node, Text: out, Err: err, Executed: true}}, nil
			}
			if out, err := e.Run(t.Context(), root.ID, "root", RunOptions{PromptLanguage: lang, Tasks: driver.TaskHooks{Dispatch: dispatch}}); err != nil || out != "原样 reply" {
				t.Fatalf("inherited rules %q, %v", out, err)
			}
			node.WorktreeKey, node.TaskID = "isolated", session.NewID()
			node.Selection.BackendRef = node.TaskID
			if out, err := e.RunHostedTask(t.Context(), node, "isolated", true, turn); err != nil || out != "原样 reply" {
				t.Fatalf("host resolved rules %q, %v", out, err)
			}
		})
	}
}

func hasHan(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

// Remove only descriptions. The full remaining schema, including enum values,
// must match across languages.
func nativeSchemaShape(t *testing.T, lang promptlang.Language, def providerapi.ToolDefinition) any {
	t.Helper()
	var schema any
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, item := range v {
				if key == "description" {
					if hasHan(item.(string)) != (lang == promptlang.ZH) {
						t.Errorf("%s %s schema description %v", lang, def.Name, item)
					}
					delete(v, key)
				} else {
					walk(item)
				}
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(schema)
	return schema
}

func TestNativePromptLanguageTools(t *testing.T) {
	directory, err := driver.NewTaskDirectory([]string{"QA / 核对"}, false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	e, root := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	e.Config.Task, e.Config.Web, e.Config.Skills = nil, nil, nil
	e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {}}
	catalog, _ := e.Skills(root.Workspace)
	for _, mode := range []string{"direct", "hosted", "star", "planet"} {
		t.Run(mode, func(t *testing.T) {
			opts := RunOptions{
				Ask: func(context.Context, Question) (string, error) { return "answer", nil },
				RecallContext: func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
					return driver.RecallResult{JSON: recallBody}, nil
				},
				GenerateImage: func(context.Context, driver.ImageArguments, func(context.Context) error) (providerapi.Usage, error) {
					return providerapi.Usage{}, nil
				},
				WorkflowPlanet: mode == "planet",
			}
			if mode != "direct" {
				opts.Tasks = driver.TaskHooks{Directory: directory, WorkflowStar: mode == "star",
					Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
						t.Fatal("unexpected dispatch")
						return nil, nil
					},
					ListModels: func(context.Context, driver.ListModelsArguments) (string, error) { return "{}", nil },
				}
			}
			english := e.registry(root, opts, catalog, nil).Definitions(tools.Env{})
			opts.PromptLanguage = promptlang.EN
			if !reflect.DeepEqual(english, e.registry(root, opts, catalog, nil).Definitions(tools.Env{})) {
				t.Fatal("omitted language differs from English")
			}
			opts.PromptLanguage = promptlang.ZH
			registry := e.registry(root, opts, catalog, nil)
			zh := registry.Definitions(tools.Env{})
			if len(zh) != len(english) {
				t.Fatal("language changed enabled tools")
			}
			var names []string
			for i, d := range zh {
				en := english[i]
				names = append(names, d.Name)
				if d.Name != en.Name || hasHan(en.Description) || !hasHan(d.Description) ||
					!reflect.DeepEqual(nativeSchemaShape(t, promptlang.ZH, d), nativeSchemaShape(t, promptlang.EN, en)) {
					t.Errorf("unexpected localized definitions %v and %v", d, en)
				}
				switch d.Name {
				case "task":
					switch mode {
					case "direct":
						requirePromptParts(t, string(d.InputSchema), "只能使用共享工作区")
						continue
					case "hosted":
						requirePromptParts(t, string(d.InputSchema), directory.KindEnumJSON())
					case "star":
						requirePromptParts(t, d.Description, "seed_outputs", "最新 state_seq", "task_summary", "非空白", "目标、约束和交付要求")
						requirePromptParts(t, en.Description, "seed_outputs", "task_summary", "nonblank", "goal, constraints and deliverables")
					}
				case "list_models", "generate_image", "recall_context":
				default:
					continue
				}
				desc, schema := driver.HostToolText(promptlang.ZH, d.Name, mode == "star")
				if d.Name == "task" && mode == "hosted" {
					schema = directory.NativeTaskSchemaFor(promptlang.ZH)
				}
				if d.Description != desc || string(d.InputSchema) != schema {
					t.Errorf("wrong shared definition for %s", d.Name)
				}
			}
			want := []string{"ask_user", "edit", "glob", "grep", "mcp_demo", "read", "shell", "skill_view", "skills_list", "web_extract", "web_search", "write"}
			if mode != "planet" {
				want = append(want, "task")
			}
			if mode == "hosted" {
				want = append(want, "list_models")
			}
			if mode == "hosted" || mode == "direct" {
				want = append(want, "generate_image", "recall_context")
			}
			slices.Sort(want)
			if !slices.Equal(names, want) {
				t.Errorf("got %v, want %v", names, want)
			}
			prompt := invocationPrompt(root, opts, driver.AllEffects, zh)
			if mode == "star" || mode == "planet" {
				if prompt != "" {
					t.Errorf("ordinary hints in workflow: %s", prompt)
				}
			} else if mode == "hosted" {
				requirePromptParts(t, prompt, "StarsCode 任务目录", "QA / 核对", "list_models", "recall_context", "generate_image")
			}
			blocked := tools.Env{ReadOnly: true, Permission: new(driver.Permission)}
			for _, d := range registry.Definitions(blocked) {
				switch d.Name {
				case "shell", "write", "edit", "mcp_demo", "task", "list_models":
					t.Errorf("exposed %s", d.Name)
				}
			}
			if _, err := registry.Execute(t.Context(), blocked, "task", json.RawMessage(`{"prompt":"x"}`)); err == nil || !hasHan(err.Error()) {
				t.Fatalf("expected localized rejection of task, got %v", err)
			}
			if mode == "direct" || mode == "hosted" {
				for _, args := range []string{`{}`, `{"prompt":" "}`} {
					if _, err := registry.Execute(t.Context(), tools.Env{}, "task", json.RawMessage(args)); err == nil || !hasHan(err.Error()) || !strings.Contains(err.Error(), "prompt") {
						t.Errorf("%s invalid prompt: %v", mode, err)
					}
				}
			}
		})
	}
}

func TestNativePromptLanguageToolResults(t *testing.T) {
	const mcpBody = `{"description":"第三方 Original description","content":"raw response 原文"}`
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		t.Run(string(lang), func(t *testing.T) {
			e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				m := req.Messages
				if m[len(m)-1].Role == providerapi.RoleUser {
					return respond(h, "",
						providerapi.ToolCall{ID: "m", Name: "mcp_demo", Arguments: `{"tool":"lookup"}`},
						providerapi.ToolCall{ID: "r", Name: "recall_context", Arguments: `{"keyword":"原文"}`},
						providerapi.ToolCall{ID: "i", Name: "generate_image", Arguments: `{"prompt":"画图 original"}`},
						providerapi.ToolCall{ID: "a", Name: "task", Arguments: `{"prompt":"resume","task_id":"old"}`},
						providerapi.ToolCall{ID: "b", Name: "task", Arguments: `{"prompt":"start"}`})
				}
				tail := m[len(m)-5:]
				if tail[0].Content != mcpBody || tail[1].Content != recallBody || tail[2].Content != driver.ImageGeneratedText(lang) {
					t.Errorf("wrong tool contents %+v", tail)
				}
				for i, code := range []string{string(driver.TaskNotResumable), "task_start_failed"} {
					body := toolResultBody(t, tail[3+i])
					if body["error"] != code || strings.Contains(body["result"], "internal") {
						t.Errorf("wrong failure receipt %v", body)
					}
					requirePromptParts(t, body["result"], lang.Text("未能确认官方会话", "No official session was confirmed"))
				}
				return respond(h, "done")
			}}))
			e.Config.Task = nil
			e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {}}
			e.mcpClients[root.ID+"/demo"] = &mcpConnection{session: testMCPResult{data: json.RawMessage(mcpBody)}, cancel: func() {}}
			opts := RunOptions{PromptLanguage: lang, PermissionTier: driver.TierFull,
				RecallContext: func(_ context.Context, a driver.RecallArgs) (driver.RecallResult, error) {
					if a.Keyword != "原文" {
						t.Errorf("changed keyword %q", a.Keyword)
					}
					return driver.RecallResult{JSON: recallBody}, nil
				},
				GenerateImage: func(_ context.Context, a driver.ImageArguments, _ func(context.Context) error) (providerapi.Usage, error) {
					if a.Prompt != "画图 original" {
						t.Errorf("changed drawing %q", a.Prompt)
					}
					return providerapi.Usage{}, nil
				},
				Tasks: driver.TaskHooks{Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
					if work[0].Spec.TaskID == "old" {
						return []driver.TaskResult{{Err: driver.TaskNotResumable}}, nil
					}
					return []driver.TaskResult{{Node: driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: session.NewID()}, Selection: driver.Selection{Driver: "codex"}}, StartReason: "task_start_failed", Text: "internal"}}, nil
				}},
			}
			if out, err := e.Run(t.Context(), root.ID, "原文", opts); err != nil || out != "done" {
				t.Fatalf("Run %q, %v", out, err)
			}
		})
	}
}

func TestNativePromptLanguageTaskTruncation(t *testing.T) {
	full := strings.Repeat("Keep 原文🌟", 2100)
	out := driver.TaskResult{Text: full, Err: errors.New(full)}
	en, zh := taskResult("", out), taskResult(promptlang.ZH, out)
	if !en.Failed || !zh.Failed || en.Digest != zh.Digest {
		t.Fatal("translation changed the full task digest or outcome")
	}
	for lang, result := range map[promptlang.Language]tools.Result{promptlang.EN: en, promptlang.ZH: zh} {
		body := toolResultBody(t, providerapi.Message{Content: result.Text})
		if body["error"] != "turn_unknown" {
			t.Errorf("unexpected %s task error code: %q", lang, body["error"])
		}
		text := body["result"]
		if len(text) > 24<<10 || !utf8.ValidString(text) || !strings.HasPrefix(text, "Keep 原文") || !strings.HasSuffix(text, "原文🌟") ||
			!strings.Contains(text, lang.Text("输出已截断", "output truncated")) {
			t.Errorf("wrong %s result truncation (%d bytes)", lang, len(text))
		}
	}
}
