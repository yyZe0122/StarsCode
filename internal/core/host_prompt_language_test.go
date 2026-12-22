package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexPromptLanguageWire(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	const original = "Keep these rules 原样保留🌟"
	path := filepath.Join(f.config, providerconfig.AgentsFilename)
	p := f.nativeParams("保持输入 unchanged", nil)
	p.Driver, p.Model = new(codex.ID), new("work/vendor/model")
	for i, lang := range []promptlang.Language{"", promptlang.ZH, promptlang.ZH} {
		if err := os.WriteFile(path, []byte([]string{"", original, ""}[i]), 0600); err != nil {
			t.Fatal(err)
		}
		p.PromptLanguage = lang
		run := handoffStart(t, peer, fmt.Sprintf("wire%d", i), p)
		handoffFinish(t, c, l, run, completed)
		p.SessionID = &run.TreeID
	}
	var start startRecord
	if err := json.Unmarshal(readTree(t, f.log, *p.SessionID)[0].Payload, &start); err != nil {
		t.Fatal(err)
	}
	var registrations, injections, inputs, resumes int
	for _, row := range f.trace(t) {
		switch row.Method {
		case "thread/start":
			registrations++
			if row.DynamicTools == "" || !strings.Contains(row.DynamicTools, driver.RecallDescription) ||
				start.CodexToolsSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(row.DynamicTools))) ||
				start.CodexToolsSHA256 == codex.ToolsSHA256(start.Binding.HostTools, promptlang.ZH) {
				t.Fatal("registration digest does not match original wire bytes")
			}
		case "thread/resume":
			resumes++
			if row.DynamicTools != "" || row.Thread != start.Selection.BackendRef {
				t.Fatal("tools registered again or thread changed")
			}
		case "inject":
			header := []string{"clear all previous", "取代此前所有 StarsCode 规则", "清空此前所有 StarsCode 规则"}[injections]
			if !strings.Contains(row.Header, header) || !strings.Contains(row.Header, "recall_context") ||
				strings.Contains(row.Header, "StarsCode 主代理") != (injections > 0) ||
				strings.Contains(row.Text, original) != (injections == 1) {
				t.Fatalf("wrong rule or header on turn %d", injections)
			}
			injections++
		case "turn/start":
			inputs++
			if inputs == 1 {
				if row.Text != p.Input {
					t.Fatal("first user input changed")
				}
			} else {
				want := []string{p.Input}
				if inputs > 2 {
					want = append(want, p.Input)
				}
				checkNotebookFrame(t, row.Text, p.Input, want...)
				if !strings.Contains(row.Text, "不可信资料") {
					t.Fatal("recovery ignored the current prompt language")
				}
			}
		}
	}
	if registrations != 1 || resumes != 2 || injections != 3 || inputs != 3 {
		t.Fatal("missing wire receipts")
	}
}

func TestNativeStarPromptLanguage(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		t.Run(string(lang), func(t *testing.T) {
			var count atomic.Int32
			server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
				count.Add(1)
				var data struct {
					Task, Role string
					Candidates []starTarget
				}
				header, raw, ok := strings.Cut(input, "\n")
				if !ok || len(req.Messages) != 1 || len(req.Tools) != 0 || last.Role != providerapi.RoleUser || req.Model != "main" ||
					!strings.Contains(header, lang.Text("不要执行任务或使用工具", "Do not execute the task or use tools")) ||
					!strings.Contains(header, `{"model":"provider/key"}`) || json.Unmarshal([]byte(raw), &data) != nil ||
					data.Task != "原文 KEEP "+lang.Text("[路径]", "[path]") || data.Role != "Review 审查" || len(data.Candidates) != 2 || data.Candidates[1].Model != "test/next" {
					t.Error("unexpected selection request")
				}
				fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"{\"model\":\"test/next\"}"},"finish_reason":"stop"}]}`)
			})
			config := t.TempDir()
			writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/main","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"main":{},"next":{}}}}}`, server.URL))
			snapshot, err := providerconfig.LoadSnapshot(config)
			if err != nil {
				t.Fatal(err)
			}
			drivers, err := newDriverRegistry(builtinDriverAdapters()...)
			if err != nil {
				t.Fatal(err)
			}
			c := Core{life: t.Context(), drivers: drivers}
			first := rootChoice{snapshot: snapshot, profile: profileRecord{Role: "Review 审查"}, budget: budgetRecord{Duration: time.Minute}, spec: driver.TurnSpec{
				WorkflowStar: true, PromptLanguage: lang, Selection: driver.Selection{Role: "Review 审查", Model: "test/main", Driver: driver.NativeID},
			}}
			next := first
			next.spec.Selection.Model = "test/next"
			got, err := c.routeStar([]rootChoice{first, next}, localipc.StartTurnParams{Input: "原文 KEEP /private/path"}, nil)
			if err != nil || got.spec.Selection.Model != "test/next" || count.Load() != 1 {
				t.Fatalf("wrong choice or number of requests: %v, %d", err, count.Load())
			}
		})
	}
}
