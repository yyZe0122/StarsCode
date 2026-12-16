package agent

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeImportFirstRequest(t *testing.T) {
	for _, steps := range []int{1, 2, 0} {
		var order []string
		var sent providerapi.CompletionRequest
		b := runBinding(runTestProvider{stream: func(_ context.Context, r providerapi.CompletionRequest, h providerapi.StreamHandler) error {
			order = append(order, "stream")
			sent = r
			return respond(h, "complete")
		}})
		b.config.ContextWindow = 16384
		e, s := newMemoryTestEngine(t, b)
		e.Config.MaxIterations = steps
		e.Config.Compaction = nil
		e.Config.Commands = map[string]providerconfig.ChatCommandConfig{"edit": {Template: "Expanded $ARGUMENTS"}}
		opts := testResumeOptions(t, s, driver.ResumePoint{})
		opts.Handoff, opts.ResumeHandoff = nil, nil
		rules := driver.NewRuleBundle(strings.Repeat("规", 1200), driver.RuleSummary{SHA256: "rules"})
		opts.Rules = &rules
		opts.RulesApplied = func(digest string) error {
			order = append(order, "rules")
			if digest != rules.SHA256() || len(sessionRecords(t, e, s.ID)) != 0 {
				t.Fatal("rules must precede the append")
			}
			return nil
		}
		// The draft alone fits the input window. The full request
		// (including the 1200-token rule) cannot fit.
		window := contextpack.UsableWindow(b.config.ContextWindow, b.config.MaxTokens, 0)
		big, _ := driver.NewHandoff(strings.Repeat("候", int(window.Tokens)-600))
		sealed, _ := driver.NewHandoff("/history must stay literal")
		want := sealed.UserMessage("Expanded 问题")
		opts.ResolveImport = func(ctx context.Context, fits func(driver.Handoff) bool, claim func(context.Context) error) (driver.Handoff, error) {
			order = append(order, "resolve")
			if err := claim(ctx); steps == 1 && err != driver.ErrImportBudget || steps != 1 && err != nil {
				t.Fatal("optional import step", steps, err)
			}
			if fits(big) || fits(driver.Handoff{}) || !fits(sealed) || len(sessionRecords(t, e, s.ID)) != 0 {
				t.Fatal("trial packet ignored the actual window or wrote a draft")
			}
			return sealed, nil
		}
		opts.HandoffApplied = func(digest string) error {
			order = append(order, "receipt")
			rows := sessionRecords(t, e, s.ID)
			if len(rows) != 1 || rows[0].Message.Content != want || digest != sealed.SHA256() {
				t.Fatal("wrong private message or digest")
			}
			return nil
		}
		if _, err := e.Run(t.Context(), s.ID, "/edit 问题", opts); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(order, []string{"resolve", "rules", "receipt", "stream"}) || !sent.SingleAttempt ||
			sent.Messages[len(sent.Messages)-1].Content != want || len(sessionRecords(t, e, s.ID)) != 2 {
			t.Fatal("wrong import delivery", order)
		}
		for _, m := range sent.Messages {
			if strings.Contains(m.Content, "候候候") {
				t.Fatal("trial content escaped")
			}
		}
		if sent.MaxOutputTokens != b.config.MaxTokens || contextpack.EstimateMessages(sent.Messages)+contextpack.EstimateTools(sent.Tools) > window.Tokens {
			t.Fatal("first request exceeds window")
		}
	}
}

func TestNativeImportRefusesBeforeAppend(t *testing.T) {
	for _, mode := range []string{"mixed", "resume", "old records", "oversize input", "empty product", "resolver error", "cancel", "overflow", "expanded input"} {
		t.Run(mode, func(t *testing.T) {
			b := runBinding(runTestProvider{stream: func(context.Context, providerapi.CompletionRequest, providerapi.StreamHandler) error {
				t.Fatal("unexpected provider call")
				return nil
			}})
			e, s := newMemoryTestEngine(t, b)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			opts := testResumeOptions(t, s, driver.ResumePoint{})
			opts.Handoff, opts.ResumeHandoff = nil, nil
			input := "question"
			sealed, _ := driver.NewHandoff("sealed")
			want, calls := error(driver.InvalidHandoff), 0
			switch mode {
			case "mixed":
				opts.Handoff = &sealed
			case "resume":
				opts.ResumeHandoff = &driver.ResumePoint{}
			case "old records":
				appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: "old"})
				want = driver.BindingMismatch
			case "oversize input":
				input = strings.Repeat("x", (1<<20)+1)
			case "empty product":
				sealed, calls = driver.Handoff{}, 1
			case "resolver error":
				want, calls = errors.New("commit refused"), 1
			case "cancel":
				want, calls = context.Canceled, 1
			case "overflow":
				sealed, _ = driver.NewHandoff(strings.Repeat("过", 66000))
				want, calls = driver.HandoffContextOverflow, 1
			case "expanded input":
				input = "/edit"
				e.Config.Commands = map[string]providerconfig.ChatCommandConfig{"edit": {Template: strings.Repeat("问", 66000)}}
				want, calls = driver.HandoffContextOverflow, 1
			}
			opts.HandoffApplied = func(string) error { t.Fatal("unexpected receipt"); return nil }
			opts.ResolveImport = func(ctx context.Context, fits func(driver.Handoff) bool, claim func(context.Context) error) (driver.Handoff, error) {
				calls--
				if mode == "resolver error" {
					return sealed, want
				}
				if mode == "cancel" {
					cancel()
					if err := claim(ctx); !errors.Is(err, context.Canceled) {
						t.Fatal("cancelled claim", err)
					}
				}
				if want == driver.HandoffContextOverflow && fits(sealed) {
					t.Fatal("trial ignored the actual input or output reserve")
				}
				return sealed, nil
			}
			before := len(sessionRecords(t, e, s.ID))
			if _, err := e.Run(ctx, s.ID, input, opts); !errors.Is(err, want) || calls != 0 || len(sessionRecords(t, e, s.ID)) != before {
				t.Fatal("unexpected result", err, want, calls)
			}
		})
	}
}

func TestNativeImportBudgetAndNoRetry(t *testing.T) {
	ctx, budget := newRunBudget(t.Context(), providerconfig.ChatConfig{MaxIterations: 2})
	defer budget.finish(ctx, nil)
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if err := budget.claimImport(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("missed deadline", err)
	}
	if budget.claimImport(ctx) != nil || budget.claimImport(ctx) != driver.ErrImportBudget || budget.claim(ctx) != nil ||
		!errors.Is(budget.claim(ctx), errMaxIterations) {
		t.Fatal("failed to reserve exactly one main request")
	}
	calls := 0
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, r providerapi.CompletionRequest, _ providerapi.StreamHandler) error {
		calls++
		if !r.SingleAttempt {
			t.Fatal("retryable first request")
		}
		return io.ErrUnexpectedEOF
	}}))
	opts := testResumeOptions(t, s, driver.ResumePoint{})
	opts.Handoff, opts.ResumeHandoff = nil, nil
	opts.ResolveImport = func(context.Context, func(driver.Handoff) bool, func(context.Context) error) (driver.Handoff, error) {
		return driver.NewHandoff("sealed")
	}
	if _, err := e.Run(t.Context(), s.ID, "question", opts); !errors.Is(err, io.ErrUnexpectedEOF) || calls != 1 || len(sessionRecords(t, e, s.ID)) != 1 {
		t.Fatal(calls, err)
	}
}
