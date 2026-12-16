package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func TestClaudePromptLanguage(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		for _, star := range []bool{false, true} {
			f := newFixture(t, "turn-task-discovery")
			spec := hostSpec(f)
			spec.PromptLanguage, spec.WorkflowStar = lang, star
			spec.RecallRegistered = true
			if star {
				spec.HostTools = driver.HostTools{TaskRegistered: true}
			}
			const original = "Keep this exact text  原文🌟"
			spec.Rules = ruleBundle(original)
			h := openHostFixture(t, f, spec)
			init := f.eventsOf(t, "initialize")[0]
			want := original
			if !star {
				want = spec.InvocationPrompt(hostMCPPrefix) + "\n\n" + original
			}
			if init.AppendSystemPrompt == nil || *init.AppendSystemPrompt != want || !star && !strings.Contains(want, lang.Text("StarsCode 主代理", "StarsCode main agent")) {
				t.Fatal("wrong Claude instructions")
			}
			reply := f.mcpReply(t, "policy-mcp-list", `"9007199254740993"`)
			var defs struct {
				Tools []struct {
					Name, Description string
					InputSchema       json.RawMessage
				}
			}
			names := spec.HostTools.Names("")
			if json.Unmarshal(reply.Result, &defs) != nil || len(defs.Tools) != len(names) {
				t.Fatal("wrong registrations")
			}
			for i, def := range defs.Tools {
				desc, schema := driver.HostToolText(lang, names[i], star)
				raw, _ := json.Marshal(json.RawMessage(schema))
				if def.Name != names[i] || def.Description != desc || string(def.InputSchema) != string(raw) {
					t.Fatalf("wrong tool %s", names[i])
				}
			}
			closeTree(t, h)
		}
	}
}

func TestClaudePromptLanguageRoute(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		f := newFixture(t, "route")
		launch, err := agentenv.PrepareContext(t.Context(), f.instance, f.configDir, f.workspace, false)
		if err != nil {
			t.Fatal(err)
		}
		const prompt = "PRIVATE 选模数据"
		result, err := Route(t.Context(), launch, testModel, "", prompt, lang)
		if err != nil || result != `{"model":"test/result"}` {
			t.Fatalf("isolated query: %q %v", result, err)
		}
		args := f.eventsOf(t, "session")[0].Args
		idx := slices.Index(args, "--system-prompt")
		if idx < 0 || !strings.Contains(args[idx+1], lang.Text("禁止执行任务或调用工具", "Never perform the task or invoke tools")) ||
			!slices.Contains(args, "--no-session-persistence") || args[slices.Index(args, "--tools")+1] != "" || strings.Contains(strings.Join(args, " "), prompt) {
			t.Fatal("wrong system prompt or tool access")
		}
		users := f.eventsOf(t, "input:user")
		if len(users) != 1 || users[0].Content != prompt {
			t.Fatal("wrong user frame")
		}
	}
}
