package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type approvalEngine struct{ Engine }

func (approvalEngine) NewSelectedSession(context.Context, driver.Selection) (string, error) {
	return "native", nil
}

func (approvalEngine) Run(ctx context.Context, _, _ string, opts agent.RunOptions) (string, error) {
	if opts.Approve == nil {
		return "", driver.ApprovalUnavailable
	}
	if opts.Selection != nil && (opts.Selection.EffectiveTier() != driver.TierFull || opts.Selection.PermissionRules.SHA256 != "bound") {
		return "", driver.BindingMismatch
	}
	result, err := opts.Approve(ctx, driver.ApprovalRequest{Effects: driver.Shell, Summary: "request"})
	return string(result), err
}

func TestNativePermissionApprovalBridge(t *testing.T) {
	engine := approvalEngine{}
	spec := driver.TurnSpec{Selection: driver.Selection{Driver: driver.NativeID,
		PermissionTier: driver.TierFull, PermissionRules: driver.PermissionRuleSummary{SHA256: "bound"}}}
	d := NewDriver(engine, Binding{})
	h, err := d.Open(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := d.Resume(t.Context(), h.Ref(), spec)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	opts := driver.TurnOptions{Approve: func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
		calls++
		if req.Effects != driver.Shell || req.Summary != "request" {
			t.Fatalf("changed request %+v", req)
		}
		return driver.Deny, nil
	}}
	for _, handle := range []driver.Handle{h, resumed} {
		if text, err := handle.RunTurn(t.Context(), "act", opts); err != nil || text != "deny" {
			t.Fatal("lost approval callback", text, err)
		}
	}
	if text, err := (turnRunner{run: engine.Run}).RunTurn(t.Context(), driver.TurnRequest{}, opts); err != nil || text != "deny" || calls != 3 {
		t.Fatal("lost direct approval callback", calls, text, err)
	}
	spec.RequireApproval = true
	if d.handle(h.Ref(), spec).selection.EffectiveTier() != driver.TierWork {
		t.Fatal("full bypassed inherited approval")
	}
}

func TestRunTurnCallsEngineOnceOnFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"fixture rejected input"}}`)
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	config := fmt.Sprintf(`{"model":"test/saved","provider":{"test":{"options":{"baseURL":%q}}},"chat":{"web":{"enabled":false},"skills":{"enabled":false}}}`, server.URL+"/v1")
	if err := os.WriteFile(filepath.Join(home, "agent.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	engine, err := agent.Open(ctx, home, t.TempDir(), agent.OpenOptions{Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	bound, err := NewTurnRunner(engine)
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("caller canceled the turn")
	canceled, cancel := context.WithCancelCause(ctx)
	cancel(stop)

	for _, test := range []struct {
		name      string
		ctx       context.Context
		input     string
		errorText string
	}{
		{"canceled context", canceled, "canceled input", stop.Error()},
		{"blank input", ctx, " \t\n", "message is required"},
		{"provider error", ctx, "  rejected input  ", "provider rejected the request"},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved, err := engine.NewSession(t.Context(), session.Plan, engine.Main)
			if err != nil {
				t.Fatal(err)
			}
			req := driver.TurnRequest{SessionID: saved.ID, Input: test.input}
			marker := driver.Event{Type: "probe", Text: test.name}
			var got []driver.Event
			emit := func(event driver.Event) { got = append(got, event) }
			runner := bound.(turnRunner)
			engineRun := runner.run
			var calls int
			var engineErr error
			runner.run = func(ctx context.Context, id, input string, opts agent.RunOptions) (string, error) {
				calls++
				if opts.PromptLanguage != "zh" {
					t.Errorf("Engine.Run language = %q, want zh", opts.PromptLanguage)
				}
				if ctx != test.ctx || id != req.SessionID || input != req.Input {
					t.Errorf("Engine.Run received ctx = %v, session ID = %q, input = %q; want original ctx, %q, %q", ctx, id, input, req.SessionID, req.Input)
				}
				opts.Emit(marker)
				if len(got) != 1 || got[0] != marker {
					t.Fatalf("Engine.Run Emit delivered %+v, want exactly %+v", got, marker)
				}
				got = nil
				text, err := engineRun(ctx, id, input, opts)
				engineErr = err
				return text, err
			}
			text, err := runner.RunTurn(test.ctx, req, driver.TurnOptions{Emit: emit, PromptLanguage: "zh"})
			if calls != 1 {
				t.Fatalf("Engine.Run called %d times, want 1", calls)
			}
			if len(got) != 0 {
				t.Errorf("failed turn emitted unexpected events: %+v", got)
			}
			if text != "" || err == nil || err != engineErr || !strings.Contains(err.Error(), test.errorText) {
				t.Fatalf("RunTurn = %q, %v; want original Engine.Run error containing %q (got %v from Engine.Run)", text, err, test.errorText, engineErr)
			}
		})
	}
}

type privateRoot struct{ value session.Session }

func (r privateRoot) GetSession(context.Context, string) (session.Session, error) {
	return r.value, nil
}

func TestNativeRootOwnership(t *testing.T) {
	owns := func(path string) bool { return path == "expected" }
	for _, tc := range []struct {
		id, parent, path string
		want             error
	}{
		{"root", "", "expected", nil},
		{"root", "parent", "expected", ErrNotRoot},
		{"other", "", "expected", ErrNotRoot},
		{"root", "", "elsewhere", ErrWorkspace},
	} {
		source := privateRoot{session.Session{ID: tc.id, ParentID: tc.parent, Workspace: tc.path}}
		if err := ReadRoot(t.Context(), source, "root", owns); err != tc.want {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
