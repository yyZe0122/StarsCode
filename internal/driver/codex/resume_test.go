package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestVerifiedTurnList(t *testing.T) {
	const row = `{"id":"head","items":[],"itemsView":"notLoaded","status":"completed"}`
	prior := strings.Replace(row, "head", "prior", 1)
	page := func(rows string) json.RawMessage {
		return json.RawMessage(`{"data":[` + rows + `],"nextCursor":"unrelated"}`)
	}
	if !matchesTurns(page(row), []string{"head"}) || !matchesTurns(page(row+","+prior), []string{"head", "prior"}) {
		t.Fatal("valid list rejected")
	}
	for _, invalid := range []string{
		"", row + "," + row, prior, strings.Replace(row, "completed", "inProgress", 1), strings.Replace(row, "notLoaded", "summary", 1),
		strings.Replace(row, "[]", "null", 1), strings.Replace(row, "[]", "[{}]", 1), strings.Replace(row, `"items":[],`, "", 1),
		strings.Replace(row, `"id"`, `"id":"wrong","id"`, 1), strings.Replace(row, `"id"`, `"ID"`, 1),
	} {
		if matchesTurns(page(invalid), []string{"head"}) {
			t.Error("accepted", invalid)
		}
	}
	for _, rows := range []string{row, prior + "," + row, row + "," + row, row + "," + prior + "," + row} {
		if matchesTurns(page(rows), []string{"head", "prior"}) {
			t.Error("accepted nonadjacent", rows)
		}
	}
}

func TestCodexRegistrationDigest(t *testing.T) {
	const empty = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"
	if got := ToolsSHA256(driver.HostTools{}, ""); got != empty {
		t.Fatal("no tools", got)
	}
	host := driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true}
	tools := dynamicTools(host, false, "")
	point := Progress{TurnID: "head", ToolsSHA256: ToolsSHA256(host, "")}
	if p, err := (Binding{ResumeHandoff: &point}).registrationDigest("thread", driver.TurnSpec{}, tools); err != nil || p != point.ToolsSHA256 {
		t.Fatal(p, err)
	}
	for _, changed := range [][]json.RawMessage{tools[:1], {tools[1], tools[0], tools[2]}, dynamicTools(host, true, "")} {
		if _, err := (Binding{ResumeHandoff: &point}).registrationDigest("thread", driver.TurnSpec{}, changed); !errors.Is(err, driver.HandoffResumeUnverified) {
			t.Fatal("accepted changed tools", err)
		}
	}
	if _, err := (Binding{PriorToolsSHA256: empty}).registrationDigest("thread", driver.TurnSpec{}, tools); !errors.Is(err, driver.BindingMismatch) {
		t.Fatal("ordinary continuation fabricated registration")
	}
}

func TestCodexResumedHandoff(t *testing.T) {
	// The real launch policy requires a private installation outside system temp.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, "starscode-resume-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	binary := filepath.Join(root, codexfixture.Name)
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, "../../core/testdata/codexfixture/cmd")
	build.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, out)
	}
	for _, behavior := range []string{
		"success", "resume-external", "resume-rollback", "resume-wrong-rpc", "resume-started", "busy",
		"resume-queued", "resume-injected", "resume-interleaved", "resume-tail-rpc", "handoff-lost-ack", "handoff-early-mismatch",
		"resume-reverted", "handoff-reverted", "delivered-reverted", "other-reverted",
		"failed", "legacy", "ordinary", "child", "commentary",
	} {
		t.Run(behavior, func(t *testing.T) {
			config, work := filepath.Join(root, behavior, "config"), filepath.Join(root, behavior, "work")
			for _, dir := range []string{config, work} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path string, v any) {
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(config, providerconfig.Filename), map[string]any{"model": "work/model", "provider": map[string]any{"work": map[string]string{"driver": ID, "executable": binary, "permission_mode": "approval"}}})
			snap, err := providerconfig.LoadSnapshot(config)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := snap.OfficialInstance(ID, "work")
			if err != nil {
				t.Fatal(err)
			}
			backend := NewDriver(instance, config, false, func(context.Context) error { return nil }, "", Binding{ModelID: "model"})
			setup := codexfixture.Scenario{Config: config, UniqueThreads: true, Approval: true}
			spec := driver.TurnSpec{Workspace: work, Selection: driver.Selection{Driver: ID, Provider: "work", Model: "work/model", Role: driver.RoleGeneral, RequestedMode: driver.Agent, Mode: driver.Agent, Permission: driver.AllEffects}, HostTools: driver.HostTools{TaskRegistered: true, ListModelsRegistered: true}}
			var points []driver.ResumePoint
			var sequence []string
			opts := driver.TurnOptions{
				Approve: func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					return driver.Deny, nil
				},
				Ask: func(context.Context, driver.Question) (string, error) { return "", errors.New("unexpected question") },
				Tasks: driver.TaskHooks{Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
					return nil, errors.New("unexpected task")
				}, ListModels: func(context.Context, driver.ListModelsArguments) (string, error) {
					return "", errors.New("unexpected model request")
				}},
				CommitProgress: func(p driver.ResumePoint) error {
					points = append(points, p)
					sequence = append(sequence, "progress")
					return nil
				},
			}
			var finals []string
			var process strings.Builder
			if behavior == "child" || behavior == "commentary" {
				spec.Child = true
				setup.HostTurns = map[string]codexfixture.HostTurn{"first": {Text: "answer", Behavior: behavior}}
				opts.ChildFinal = func(text string) { finals = append(finals, text) }
				opts.Emit = func(e driver.Event) {
					if e.Type == "thinking" {
						process.WriteString(e.Text)
					}
				}
			}
			write(filepath.Join(work, codexfixture.ConfigFile), setup)
			h, err := backend.Open(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			text, err := h.RunTurn(t.Context(), "first", opts)
			if closeErr := h.Close(t.Context()); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			if spec.Child {
				if len(points) != 0 || behavior == "child" && (text != "answer" || process.Len() != 0 || !slices.Equal(finals, []string{"answer"})) ||
					behavior == "commentary" && (text != "" || process.String() != "answer" || len(finals) != 0) {
					t.Fatal(text, process.String(), points, finals)
				}
				return
			}
			if len(points) != 1 || !points[0].CodexEvidence() || points[0].ToolsSHA256 != h.(driver.RegistrationReporter).RegistrationSHA256() {
				t.Fatal("missing first progress", points)
			}
			setup.Behavior = behavior
			write(filepath.Join(work, codexfixture.ConfigFile), setup)
			spec.Selection.BackendRef = h.Ref()
			ordinary := behavior == "legacy" || behavior == "ordinary"
			if ordinary {
				if behavior == "ordinary" {
					backend.binding.PriorToolsSHA256 = points[0].ToolsSHA256
				}
			} else {
				backend.binding.ResumeHandoff = &Progress{TurnID: points[0].TurnID, ToolsSHA256: points[0].ToolsSHA256}
				spec.Rules = driver.NewRuleBundle("rule text", driver.RuleSummary{SHA256: "rule hash"})
				body, _ := driver.NewHandoff("delta")
				opts.Handoff = &body
				opts.RulesApplied = func(hash string) error {
					if hash != "rule hash" {
						t.Error("bad rule hash")
					}
					sequence = append(sequence, "rules")
					return nil
				}
				opts.HandoffApplied = func(hash string) error {
					if hash != body.SHA256() {
						t.Error("bad body hash")
					}
					sequence = append(sequence, "receipt")
					return nil
				}
			}
			h, err = backend.Resume(t.Context(), spec.Selection.BackendRef, spec)
			if err == nil {
				if h.Ref() != spec.Selection.BackendRef {
					t.Fatal("changed thread")
				}
				_, err = h.RunTurn(t.Context(), "second", opts)
				if e := h.Close(t.Context()); e != nil {
					t.Fatal(e)
				}
			}
			var methods []string
			raw, readErr := os.ReadFile(filepath.Join(work, codexfixture.TraceFile))
			if readErr != nil {
				t.Fatal(readErr)
			}
			for line := range strings.Lines(string(raw)) {
				var r codexfixture.Record
				if e := json.Unmarshal([]byte(line), &r); e != nil {
					t.Fatal(e)
				}
				switch r.Method {
				case "thread/start":
					if r.DynamicTools == "" || points[0].ToolsSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(r.DynamicTools))) {
						t.Error("digest differs from actual registration")
					}
				case "thread/resume", "thread/turns/list", "thread/inject_items", "turn/start":
					if r.Thread != spec.Selection.BackendRef || r.DynamicTools != "" {
						t.Fatal("wrong thread or reregistered")
					}
					if r.Method == "turn/start" && !ordinary && r.Text != "first" && r.Text != opts.Handoff.UserMessage("second") {
						t.Fatal("wrong handoff input")
					}
					methods = append(methods, r.Method)
				}
			}
			const list = "thread/turns/list"
			want := []string{"thread/inject_items", "turn/start", list, "thread/resume", list, "thread/inject_items", list, "turn/start", list}
			receipts := []string{"progress"}
			switch behavior {
			case "resume-external", "resume-rollback", "resume-wrong-rpc", "resume-started", "resume-reverted":
				want = want[:3]
			case "busy":
				want = want[:4]
			case "resume-queued":
				want = want[:5]
			case "resume-injected":
				want = want[:7]
				receipts = append(receipts, "rules")
			case "handoff-lost-ack", "handoff-early-mismatch", "handoff-reverted":
				want = want[:8]
				receipts = append(receipts, "rules")
			case "failed", "delivered-reverted", "resume-interleaved", "resume-tail-rpc":
				if behavior == "failed" || behavior == "delivered-reverted" {
					want = want[:8]
				}
				receipts = append(receipts, "rules", "receipt")
			case "ordinary", "legacy":
				want = []string{"thread/inject_items", "turn/start", "thread/resume", "thread/inject_items", "turn/start"}
				if behavior == "ordinary" {
					receipts = append(receipts, "progress")
				}
			case "success", "other-reverted":
				receipts = append(receipts, "rules", "receipt", "progress")
			}
			if !slices.Equal(methods, want) || !slices.Equal(sequence, receipts) {
				t.Fatalf("methods %v / %v, receipts %v / %v, err=%v", methods, want, sequence, receipts, err)
			}
			unsent := len(want) < 8 && !ordinary
			historyFailed := behavior == "delivered-reverted" || behavior == "resume-interleaved" || behavior == "resume-tail-rpc"
			unconfirmed := behavior == "handoff-lost-ack" || behavior == "handoff-early-mismatch" || behavior == "handoff-reverted"
			if errors.Is(err, driver.HandoffHistoryUnverified) != historyFailed ||
				errors.Is(err, driver.HandoffResumeUnverified) != unsent ||
				errors.Is(err, driver.HandoffUnconfirmed) != unconfirmed ||
				(err == nil) != (ordinary || behavior == "success" || behavior == "other-reverted") {
				t.Fatal("wrong delivery outcome", err)
			}
			if len(points) == 2 && (points[1].TurnID == points[0].TurnID || points[1].ToolsSHA256 != points[0].ToolsSHA256) {
				t.Fatal("bad progress", points)
			}
		})
	}
}

func TestCodexInterleavedToolSettlement(t *testing.T) {
	var got []*driver.ToolEvidence
	p := turnProjection{items: map[string]*projectedItem{}, emit: func(e driver.Event) {
		if e.Type == "tool_end" {
			got = append(got, e.ToolEvidence)
		}
	}}
	for _, id := range []string{"one", "two"} {
		if err := p.lifecycle(itemNotice{Type: "commandExecution", ID: id}, false); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"two", "one", "one"} {
		if err := p.lifecycle(itemNotice{Type: "commandExecution", ID: id, Status: "completed", ExitCode: new(i)}, true); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, []*driver.ToolEvidence{{Kind: "shell", State: "completed", ExitCode: new(0)}, {Kind: "shell", State: "failed", ExitCode: new(1), Reason: "nonzero_exit"}}) {
		t.Fatal("crossed settlements", got)
	}
}
