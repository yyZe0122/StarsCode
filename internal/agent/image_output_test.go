package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestDrawingRejectsInlineMediaBeforeHistory(t *testing.T) {
	const raw = `{"prompt":"use \u0064ata:image\/png;base64,QUJD"}`
	check := func(msg providerapi.Message) {
		t.Helper()
		if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Arguments != "{}" || msg.Replay != nil {
			t.Error("drawing payload retained in tool arguments or provider replay")
		}
	}
	calls := 0
	e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		calls++
		if calls == 1 {
			return providerapi.EmitResponse(providerapi.CompletionResponse{
				Outcome: providerapi.CompletionComplete, FinishReason: "tool_use",
				ToolCalls: []providerapi.ToolCall{{ID: "draw", Name: "generate_image", Arguments: raw}},
				Replay:    &providerapi.Replay{Provider: "anthropic", Model: "model", Data: json.RawMessage(`[{"type":"tool_use","input":` + raw + `}]`)},
			}, h)
		}
		check(req.Messages[len(req.Messages)-2])
		return respond(h, "done")
	}}))
	_, err := e.Run(t.Context(), root.ID, "draw", RunOptions{
		GenerateImage: func(context.Context, driver.ImageArguments, func(context.Context) error) (providerapi.Usage, error) {
			t.Error("inline media passed to drawing callback")
			return providerapi.Usage{}, driver.InvalidSelection
		},
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d, err=%v", calls, err)
	}
	check(sessionRecords(t, e, root.ID)[1].Message)
}

func TestImageOutputHistory(t *testing.T) {
	const webp = "RIFF....WEBPprivate"
	usage := providerapi.Usage{InputTokens: 7, OutputTokens: 3}
	for _, tc := range []struct {
		name    string
		images  int
		caption string
		valid   bool
	}{
		{"pure image", 1, "", true},
		{"planet", 1, "caption", true},
		{"missing", 0, "text", false},
		{"duplicate", 2, "text", false},
		{"truncated", 1, "partial", false},
		{"tool", 1, "text", false},
		{"invalid reference", 1, "text", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inbox := make(chan string, 1)
			calls, writes := 0, 0
			e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(ctx context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				calls++
				if calls != 1 || req.WriteImage == nil || len(req.Tools) != 0 {
					t.Fatal("expected exactly one generation without ordinary tools")
				}
				inbox <- "queued during generation"
				for i := range tc.images {
					// Even an adapter ignoring callback errors cannot publish a duplicate.
					err := req.WriteImage(ctx, []byte(webp))
					if (err != nil) != (tc.name == "invalid reference" || i > 0) {
						t.Fatal("unexpected image callback result")
					}
				}
				result := providerapi.CompletionResponse{Outcome: providerapi.CompletionComplete, Content: tc.caption,
					Usage: usage, Replay: &providerapi.Replay{Data: []byte(`[{"private":true}]`)}}
				switch tc.name {
				case "truncated":
					result.Outcome = providerapi.CompletionTruncated
				case "tool":
					result.ToolCalls = []providerapi.ToolCall{questionCall("unexpected")}
				}
				return providerapi.EmitResponse(result, h)
			}}))
			ref := mediaFixture(root.ID)
			ref.MIME, ref.Bytes = "image/webp", len(webp)
			if tc.name == "invalid reference" {
				ref.MediaID = ""
			}
			write := func(_ context.Context, data []byte) (providerapi.MediaRef, error) {
				writes++
				if string(data) != webp {
					t.Fatal("wrong image")
				}
				return ref, nil
			}
			id := root.ID
			var text string
			var err error
			if tc.name == "planet" {
				id = session.NewID()
				node := driver.AdmittedNode{
					ParentRef: driver.ParentRef{TreeID: root.ID, TaskID: id, Seq: 1}, ParentTaskID: root.ID, Workspace: root.Workspace,
					Selection: driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, Model: e.Main, Mode: driver.Agent},
					Budget:    driver.TaskBudget{Steps: 1, LimitedSteps: true, Duration: time.Minute},
				}
				text, err = e.RunHostedTask(t.Context(), node, "draw", true, driver.TurnOptions{
					WorkflowPlanet: true, WriteImage: write, TaskRules: &driver.RuleBundle{},
					TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
				})
			} else {
				text, err = e.Run(t.Context(), id, "draw", RunOptions{WriteImage: write, Inbox: inbox})
			}
			if (err == nil) != tc.valid || text != tc.caption || calls != 1 || writes != min(tc.images, 1) {
				t.Fatalf("text=%q err=%v calls=%d writes=%d", text, err, calls, writes)
			}
			records := sessionRecords(t, e, id)
			if len(records) != 2 || records[1].Usage != usage {
				t.Fatal("missing usage or extra history")
			}
			m := records[1].Message
			got, ok := m.MediaRef()
			if m.Role != providerapi.RoleAssistant || m.Replay != nil || m.ToolCalls != nil || m.Text() != tc.caption ||
				ok != tc.valid || ok && (got != ref || m.Content != "") {
				t.Fatal("unexpected assistant history")
			}
		})
	}
}

func TestNoRetryGenerationOrVideo(t *testing.T) {
	for _, mode := range []string{"generation", "video", "historical video"} {
		for _, failure := range []error{io.ErrUnexpectedEOF, errors.New("context_length_exceeded")} {
			t.Run(mode+"/"+failure.Error(), func(t *testing.T) {
				calls := 0
				b := runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, _ providerapi.StreamHandler) error {
					calls++
					if (req.WriteImage != nil) != (mode == "generation") {
						t.Fatal("unexpected generation mode")
					}
					return failure
				}})
				b.config.ContextWindow = 0
				e, s := newMemoryTestEngine(t, b)
				e.Config.Compaction, e.Config.MaxIterations = nil, 4
				var summary providerapi.CompletionRequest
				setCompactModel(e, capturedSummary(&summary), 8192, 2048)
				appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: "old"})
				appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: "answer"})
				ref := mediaFixture(s.ID)
				ref.MIME, ref.DurationMS = "video/mp4", 1000
				var opts RunOptions
				switch mode {
				case "generation":
					opts.WriteImage = func(context.Context, []byte) (providerapi.MediaRef, error) {
						t.Fatal("unexpected image")
						return providerapi.MediaRef{}, nil
					}
				case "video":
					opts.Media = &ref
				case "historical video":
					m, err := providerapi.NewMediaMessage(providerapi.RoleUser, "", ref)
					if err != nil {
						t.Fatal(err)
					}
					appendTestMessage(t, e, s.ID, m)
				}
				_, err := e.Run(t.Context(), s.ID, "now", opts)
				if !errors.Is(err, failure) || calls != 1 || summary.Messages != nil {
					t.Fatalf("requests=%d compacted=%t err=%v", calls, summary.Messages != nil, err)
				}
			})
		}
	}
}
