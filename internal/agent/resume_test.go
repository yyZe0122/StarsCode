package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func testResumeOptions(t *testing.T, s session.Session, p driver.ResumePoint) RunOptions {
	t.Helper()
	body, err := driver.NewHandoff("/history stays literal")
	if err != nil {
		t.Fatal(err)
	}
	return RunOptions{
		Selection:     &driver.Selection{Driver: driver.NativeID, Model: s.Model, Mode: driver.Agent, Role: s.Kind, BackendRef: s.ID},
		ResumeHandoff: &p, Handoff: &body, HandoffApplied: func(string) error { return nil }, Rules: &driver.RuleBundle{},
	}
}

func TestNativeResumeProgressAndDelivery(t *testing.T) {
	var order []string
	long := strings.Repeat("answer", 7000)
	var requests []providerapi.CompletionRequest
	provider := runTestProvider{stream: func(_ context.Context, r providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		requests = append(requests, r)
		order = append(order, "stream")
		if len(requests) == 1 {
			return respond(h, long)
		}
		return respond(h, "done")
	}}
	e, s := newTestEngine(t, runBinding(provider))
	var point driver.ResumePoint
	commit := func(p driver.ResumePoint) error {
		if _, err := e.store.Acquire(t.Context(), s.ID); !errors.Is(err, session.ErrBusy) {
			t.Fatal("lease dropped before progress", err)
		}
		rows := sessionRecords(t, e, s.ID)
		current, err := e.store.Get(t.Context(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal([]any{rows[len(rows)-1], current.SummaryThrough, current.Summary, current.SummaryReplay})
		if err != nil || p.LastMessageID != int64(len(rows)) || p.NativeSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || !p.ValidFor(driver.NativeID) {
			t.Fatal("wrong progress", p, err)
		}
		point = p
		order = append(order, "commit")
		return nil
	}
	if _, err := e.Run(t.Context(), s.ID, "initial", RunOptions{CommitProgress: commit}); err != nil {
		t.Fatal(err)
	}
	opts := testResumeOptions(t, s, point)
	bundle := driver.NewRuleBundle("rules", driver.RuleSummary{SHA256: "rule-digest"})
	opts.Rules = &bundle
	opts.RulesApplied = func(digest string) error {
		if digest != bundle.SHA256() || len(sessionRecords(t, e, s.ID)) != 2 {
			t.Fatal("rules after append")
		}
		order = append(order, "rules")
		return nil
	}
	opts.HandoffApplied = func(digest string) error {
		rows := sessionRecords(t, e, s.ID)
		if digest != opts.Handoff.SHA256() || len(rows) != 3 || rows[2].Message.Content != opts.Handoff.UserMessage("new question") {
			t.Fatal("handoff not appended exactly once")
		}
		order = append(order, "receipt")
		return nil
	}
	opts.CommitProgress = commit
	if _, err := e.Run(t.Context(), s.ID, "new question", opts); err != nil {
		t.Fatal(err)
	}
	if point.LastMessageID != 4 || !slices.Equal(order, []string{"stream", "commit", "rules", "receipt", "stream", "commit"}) {
		t.Fatalf("delivery order %v", order)
	}
	request := requests[1]
	n := len(request.Messages)
	if !request.SingleAttempt || request.Messages[n-2].Content != long || request.Messages[n-1].Content != opts.Handoff.UserMessage("new question") {
		t.Fatal("trimmed history or retryable first request")
	}
	if _, err := e.Run(t.Context(), s.ID, "again", opts); !errors.Is(err, driver.HandoffResumeUnverified) || len(requests) != 2 || len(sessionRecords(t, e, s.ID)) != 4 {
		t.Fatal("stale progress accepted", err)
	}
}

func TestNativeResumeStopsBeforeMutation(t *testing.T) {
	for _, mode := range []string{"pending tools", "modified tail", "summary changed", "workspace", "overflow", "rules refused", "wrong root", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			b := runBinding(runTestProvider{stream: func(context.Context, providerapi.CompletionRequest, providerapi.StreamHandler) error {
				t.Fatal("unexpected provider request")
				return nil
			}})
			if mode == "overflow" {
				b.config.ContextWindow = 4096
			}
			e, s := newMemoryTestEngine(t, b)
			appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: "initial"})
			appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: "final"})
			setTestSummary(t, e, s.ID, "full summary", 2)
			rows := sessionRecords(t, e, s.ID)
			if mode == "modified tail" {
				rows[1].Message.Content = "old final"
			}
			raw, err := json.Marshal([]any{rows[1], 2, "full summary", nil})
			if err != nil {
				t.Fatal(err)
			}
			p := driver.ResumePoint{LastMessageID: 2, NativeSHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
			opts := testResumeOptions(t, s, p)
			opts.HandoffApplied = func(string) error { t.Fatal("unexpected receipt"); return nil }
			want := error(driver.HandoffResumeUnverified)
			switch mode {
			case "pending tools":
				appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, ToolCalls: []providerapi.ToolCall{questionCall("pending")}})
			case "summary changed":
				setTestSummary(t, e, s.ID, "changed", 2)
			case "workspace":
				e.Workspace = t.TempDir()
			case "overflow":
				want = driver.HandoffContextOverflow
			case "wrong root":
				opts.Selection.BackendRef = session.NewID()
				want = driver.InvalidHandoff
			case "rollback":
				opts.ResumeHandoff.LastMessageID++
			case "rules refused":
				want = errors.New("receipt denied")
				opts.Rules = &driver.RuleBundle{Text: "rule"}
				opts.RulesApplied = func(string) error { return want }
			}
			before := len(sessionRecords(t, e, s.ID))
			if _, err := e.Run(t.Context(), s.ID, "question", opts); !errors.Is(err, want) || len(sessionRecords(t, e, s.ID)) != before {
				t.Fatalf("unexpected mutation, err=%v, want=%v", err, want)
			}
		})
	}
}

func TestNativeHandoffNeverRetriesFirstRequest(t *testing.T) {
	calls := 0
	b := runBinding(runTestProvider{stream: func(_ context.Context, r providerapi.CompletionRequest, _ providerapi.StreamHandler) error {
		calls++
		if !r.SingleAttempt {
			t.Error("retry allowed")
		}
		return io.ErrUnexpectedEOF
	}})
	e, s := newMemoryTestEngine(t, b)
	opts := testResumeOptions(t, s, driver.ResumePoint{})
	opts.ResumeHandoff = nil
	opts.CommitProgress = func(driver.ResumePoint) error { t.Fatal("committed failed turn"); return nil }
	if _, err := e.Run(t.Context(), s.ID, "new", opts); !errors.Is(err, io.ErrUnexpectedEOF) || calls != 1 || len(sessionRecords(t, e, s.ID)) != 1 {
		t.Fatal(err, calls)
	}
}

func TestNativeSettledFileEvidence(t *testing.T) {
	const body = "private file contents"
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		calls++
		if calls == 1 {
			return respond(h, "work in progress",
				providerapi.ToolCall{ID: "a", Name: "write", Arguments: `{"path":"one.txt","content":"private file contents"}`},
				providerapi.ToolCall{ID: "b", Name: "read", Arguments: `{"path":"one.txt"}`},
				providerapi.ToolCall{ID: "c", Name: "read", Arguments: fmt.Sprintf(`{"path":%q}`, outside)},
				providerapi.ToolCall{ID: "d", Name: "read", Arguments: `{"path":"missing.txt"}`},
				providerapi.ToolCall{ID: "e", Name: "mcp_unregistered_private", Arguments: "{}"})
		}
		return respond(h, "final")
	}}))
	var proofs []driver.ToolEvidence
	approvals := 0
	_, err := e.Run(t.Context(), s.ID, "start", RunOptions{PermissionTier: driver.TierWork, Approve: func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
		approvals++
		if req.Summary != fmt.Sprintf("read %q", outside) || req.Effects != 0 {
			t.Errorf("unexpected approval request: %+v", req)
			return driver.Deny, nil
		}
		return driver.Allow, nil
	}, Emit: func(event Event) {
		if event.ToolEvidence != nil {
			if event.Type != "tool_end" {
				t.Errorf("unexpected proof on %s", event.Type)
			}
			proofs = append(proofs, *event.ToolEvidence)
		}
	}})
	if err != nil || len(proofs) != 4 || approvals != 1 {
		t.Fatal(err, proofs, approvals)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	for i, name := range []string{"write", "read"} {
		if proofs[i] != (driver.ToolEvidence{Kind: name, State: "completed", Path: "one.txt", SHA256: digest}) {
			t.Fatal(proofs)
		}
	}
	if proofs[2] != (driver.ToolEvidence{Kind: "read", State: "completed"}) || proofs[3].State != "failed" || proofs[3].Path != "" || proofs[3].SHA256 != "" {
		t.Fatal(proofs)
	}
}

func TestNativeChildFinalOnlyAfterToolLoop(t *testing.T) {
	for _, failed := range []bool{false, true} {
		calls := 0
		e, root := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
			calls++
			if calls == 1 {
				return respond(h, "planning", providerapi.ToolCall{ID: "read", Name: "read", Arguments: `{"path":"missing.txt"}`})
			}
			if failed {
				return providerapi.EmitResponse(providerapi.CompletionResponse{Content: "draft", Outcome: providerapi.CompletionTruncated, FinishReason: "length"}, h)
			}
			return respond(h, "final")
		}}))
		node := driver.AdmittedNode{ParentRef: driver.ParentRef{TreeID: root.ID, TaskID: session.NewID(), Seq: 2}, ParentTaskID: root.ID, Workspace: e.Workspace,
			Selection: driver.Selection{Driver: driver.NativeID, Model: e.Main, Mode: driver.Agent, Role: driver.RoleGeneral},
			Budget:    driver.TaskBudget{Steps: 2, LimitedSteps: true, Duration: time.Minute}}
		var finals []string
		_, err := e.RunHostedTask(t.Context(), node, "start", true, driver.TurnOptions{
			TaskRules: &driver.RuleBundle{}, TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
			ChildFinal: func(answer string) { finals = append(finals, answer) },
		})
		if calls != 2 || (err != nil) != failed || failed && len(finals) != 0 || !failed && !slices.Equal(finals, []string{"final"}) {
			t.Fatal(calls, finals, err)
		}
	}
}
