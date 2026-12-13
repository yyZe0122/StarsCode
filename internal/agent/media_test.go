package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func mediaFixture(tree string) providerapi.MediaRef {
	return providerapi.MediaRef{
		WorkspaceKey: strings.Repeat("a", 64), TreeID: tree, MediaID: session.NewID(),
		MIME: "image/png", Bytes: 8, SHA256: strings.Repeat("b", 64),
	}
}

func TestMediaRootReplayAndCompaction(t *testing.T) {
	var requests []providerapi.CompletionRequest
	p := nativeCompactionProvider{
		Provider: runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
			requests = append(requests, req)
			return respond(h, "done")
		}},
		compact: func(context.Context, providerapi.CompletionRequest, string) (*providerapi.Replay, error) {
			t.Fatal("media window reached native compaction")
			return nil, nil
		},
	}
	e, s := newMemoryTestEngine(t, nativeCompactionBinding(p))
	var summary providerapi.CompletionRequest
	setCompactModel(e, capturedSummary(&summary), 8192, 2048)
	ref := mediaFixture(s.ID)
	appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: "earlier"})
	var through int64
	for _, text := range []string{"", "caption"} {
		m, err := providerapi.NewMediaMessage(providerapi.RoleAssistant, text, ref)
		if err != nil {
			t.Fatal(err)
		}
		through = appendTestMessage(t, e, s.ID, m)
	}
	opts := RunOptions{Media: &ref, ReadMedia: func(context.Context, providerapi.MediaRef) ([]byte, error) {
		t.Fatal("Engine read media bytes")
		return nil, nil
	}}
	if _, err := e.Run(t.Context(), s.ID, "", opts); err != nil {
		t.Fatal(err)
	}
	if got := requests[0].Messages; len(got) != 5 || got[3].Content != "caption" || got[3].Blocks != nil {
		t.Fatal("assistant image was replayed or lost its caption")
	}
	appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: strings.Repeat("x", 8500)})
	if err := e.Compact(t.Context(), s.ID, ""); err != nil {
		t.Fatal(err)
	}
	head := summaryPromptRecords(t, summary, "", "")
	if len(head) != 2 || head[1].Content != "caption" || head[1].Blocks != nil || summary.ReadMedia != nil ||
		readCompactionSession(t, e, s.ID).SummaryThrough != through {
		t.Fatal("summary did not stop at the text prefix")
	}
	opts.Media = nil
	if _, err := e.Run(t.Context(), s.ID, "continue", opts); err != nil {
		t.Fatal(err)
	}
	for i, req := range requests {
		images := 0
		for _, m := range req.Messages {
			if got, ok := m.MediaRef(); ok {
				images++
				if got != ref || m.Role != providerapi.RoleUser || m.Text() != "" {
					t.Fatalf("request %d replayed the wrong image", i)
				}
			}
		}
		if images != 1 || req.ReadMedia == nil {
			t.Fatalf("request %d lost the original image or its reader", i)
		}
	}
	if _, err := e.Run(t.Context(), s.ID, strings.Repeat("x", 16000), opts); err == nil || !strings.Contains(err.Error(), "exceeds the model context window") || len(requests) != 2 {
		t.Fatalf("expected local overflow without dropping the image, requests=%d err=%v", len(requests), err)
	}
}

func TestMediaPlanetReusesReferenceOnlyOnNewAdmission(t *testing.T) {
	var req providerapi.CompletionRequest
	e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, request providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		req = request
		return respond(h, "done")
	}}))
	node := driver.AdmittedNode{
		ParentRef: driver.ParentRef{TreeID: root.ID, TaskID: session.NewID()}, ParentTaskID: root.ID, Workspace: root.Workspace,
		Selection: driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, Model: e.Main, Mode: driver.Agent},
		Budget:    driver.TaskBudget{Steps: 1, LimitedSteps: true, Duration: time.Minute},
	}
	ref := mediaFixture(root.ID)
	turn := driver.TurnOptions{
		WorkflowPlanet: true, Media: &ref, TaskRules: &driver.RuleBundle{},
		TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
		ReadMedia: func(context.Context, providerapi.MediaRef) ([]byte, error) {
			t.Fatal("child read media bytes")
			return nil, nil
		},
	}
	for i, prompt := range []string{"old", "same image", "text only"} {
		node.Seq++
		if i == 2 {
			turn.Media, turn.ReadMedia = nil, nil
		}
		if _, err := e.RunHostedTask(t.Context(), node, prompt, i == 0, turn); err != nil {
			t.Fatal(err)
		}
		last := len(req.Messages) - 1
		for _, m := range req.Messages[:last] {
			if m.Blocks != nil {
				t.Fatal("replayed an old attempt")
			}
		}
		got, present := req.Messages[last].MediaRef()
		if req.Messages[2].Text() != "old" || req.Messages[last].Text() != prompt || present != (turn.Media != nil) ||
			present && got != ref || (req.ReadMedia != nil) != present {
			t.Fatalf("wrong input for attempt %d", i)
		}
	}
}

func TestMediaBudgetAndProtectedTail(t *testing.T) {
	ref := mediaFixture(session.NewID())
	for _, tc := range []struct{ ms, extra int64 }{{0, 1024}, {1000, 1024}, {1001, 1536}} {
		if tc.ms > 0 {
			ref.MIME, ref.DurationMS = "video/mp4", tc.ms
		}
		m, err := providerapi.NewMediaMessage(providerapi.RoleUser, "图 abcd", ref)
		if err != nil {
			t.Fatal(err)
		}
		if contextpack.EstimateMessage(m) != contextpack.PerMessageOverhead+contextpack.EstimateText(m.Text())+tc.extra {
			t.Fatalf("wrong media estimate for %d ms", tc.ms)
		}
		msgs := []providerapi.Message{{Role: providerapi.RoleUser, Content: "old"}, m,
			{Role: providerapi.RoleAssistant, Content: strings.Repeat("x", 100)}, {Role: providerapi.RoleUser, Content: "next"}}
		for _, short := range []int64{0, 1} {
			budget := contextpack.Budget{Known: true, Tokens: contextpack.EstimateMessages(msgs[1:]) - short}
			packed := contextpack.Pack(msgs, contextpack.PackOptions{Budget: budget, MaxToolResultRunes: 16})
			if packed.OverBudget != (short == 1) || packed.DroppedTurns != 1 || packed.TrimmedBodies != 0 || len(packed.Messages) != 3 {
				t.Fatal("packing crossed the first media input")
			}
		}
	}
}
