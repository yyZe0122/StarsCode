package driver

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func TestHostToolPromptLanguage(t *testing.T) {
	hasHan := func(s string) bool {
		return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
	}
	describe := regexp.MustCompile(`"description":"([^"]+)"`)
	for _, tc := range []struct {
		name   string
		star   bool
		nested int
	}{
		{"task", false, 5}, {"task_batch", false, 5}, {"task", true, 15}, {"list_models", false, 2}, {"generate_image", false, 0}, {"recall_context", false, 1},
	} {
		en, base := HostToolText("", tc.name, tc.star)
		zh, schema := HostToolText(promptlang.ZH, tc.name, tc.star)
		if hasHan(en) || !hasHan(zh) || !json.Valid([]byte(schema)) || hasHan(base) ||
			describe.ReplaceAllString(base, "") != describe.ReplaceAllString(schema, "") {
			t.Fatalf("tool shape or language mismatch for %v", tc)
		}
		descriptions := describe.FindAllStringSubmatch(schema, -1)
		if len(descriptions) != tc.nested {
			t.Fatalf("missing nested descriptions for %v", tc)
		}
		for _, match := range descriptions {
			if !hasHan(match[1]) {
				t.Fatalf("untranslated field %s", match[1])
			}
		}
		if tc.star {
			for _, text := range []string{en, zh} {
				for _, part := range []string{"next_after_id", "state_seq", "can_seed", "seed_outputs", `{"port_id":"task_summary","type_id":"task_summary","modality":"text"}`, "auto_model", "review_seq", "can_complete"} {
					if !strings.Contains(text, part) {
						t.Errorf("supervisor missing %s", part)
					}
				}
				if strings.Contains(text, "profile_ref") {
					t.Error("ordinary task guidance in supervisor")
				}
			}
			if !strings.Contains(zh, "目标、约束和交付要求") || !strings.Contains(zh, "禁止复制全部历史") ||
				!strings.Contains(en, "goal, constraints and deliverables") || !strings.Contains(en, "Never copy the full history") {
				t.Error("missing task summary boundary")
			}
		}
	}
}

func TestHostInvocationPromptLanguage(t *testing.T) {
	const role = "Copy the exact Unicode identifier"
	dir, err := NewTaskDirectory([]string{role}, false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	spec := TurnSpec{PromptLanguage: promptlang.ZH, Selection: Selection{Driver: "claude", Role: role, Model: "keep/model", Permission: Task},
		HostTools: HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}, Directory: dir}
	header := spec.InvocationPrompt("mcp__starscode__")
	for _, part := range []string{"主代理", "keep/model", role, "mcp__starscode__task", "mcp__starscode__list_models", "mcp__starscode__generate_image", "mcp__starscode__recall_context", "StarsCode 任务目录", "禁止通过查看配置文件或凭据"} {
		if !strings.Contains(header, part) {
			t.Errorf("missing %q", part)
		}
	}
	if !strings.HasSuffix(header, dir.data) || !strings.Contains(dir.NativeTaskSchemaFor(promptlang.ZH), dir.KindEnumJSON()) {
		t.Fatal("directory data was translated")
	}
	spec.Child, spec.HostTools, spec.Selection.Permission = true, HostTools{}, 0
	header = spec.InvocationPrompt("")
	if !strings.Contains(header, "子代理") || !strings.Contains(header, "不能委派") || strings.Contains(header, "list_models") || strings.Contains(header, "任务目录") {
		t.Fatal("wrong child tools")
	}
	spec.WorkflowPlanet = true
	if spec.InvocationPrompt("") != "" {
		t.Fatal("ordinary invocation sent to planet")
	}
	if _, err := ParseTaskArgumentsFor(promptlang.ZH, []byte(`{"prompt":" "}`)); err == nil || !strings.Contains(err.Error(), "非空白") {
		t.Fatal("missing localized argument error")
	}
	for _, result := range []TaskResult{{Err: TaskNotResumable}, {StartReason: "task_start_failed"}, {StartReason: "task_start_failed", Node: AdmittedNode{Selection: Selection{BackendRef: "uuid"}}}} {
		got := result.ForToolIn(promptlang.ZH)
		if got.Err != result.ForTool().Err || !strings.Contains(got.Text, "禁止自动") && !strings.Contains(got.Text, "禁止用它") {
			t.Fatal("wrong task failure guidance")
		}
	}
	if got := (TaskResult{Text: ImageGenerated}).ForToolIn(promptlang.ZH); got.Text != ImageGenerated || ImageGeneratedText(promptlang.ZH) == ImageGenerated {
		t.Fatal("translated a model result or missed host image confirmation")
	}
}
