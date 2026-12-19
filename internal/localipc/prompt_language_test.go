package localipc

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func promptLanguageParams(lang promptlang.Language) map[string]any {
	profile, launch := preflightParams(), workflowStartTarget()
	profile.PromptLanguage, launch.PromptLanguage = lang, lang
	draft := ModelRuleDraft{PromptLanguage: lang, Target: ModelRuleTarget{Scope: "global", Model: "p/chat"}, ExpectedRevision: indexKey, Text: "原文"}
	return map[string]any{
		methodStartTurn: StartTurnParams{PromptLanguage: lang, Workspace: "/work", Input: "原文"},
		PrepareHandoff:  PrepareHandoffParams{PromptLanguage: lang, Workspace: "/work", TreeID: testTree, Driver: "codex", Model: "p/chat"},
		ReadSharedContext: ReadSharedContextParams{PromptLanguage: lang, Workspace: "/work", TreeID: testTree, HeadSeq: 8,
			Target: &SharedContextTarget{Driver: "codex", Model: "p/chat", Action: "resume", Mode: "plan"}},
		ProfilePreflight:  profile,
		WorkflowPreflight: WorkflowPreflightParams{PromptLanguage: lang, Workspace: launch.Workspace, Ref: launch.Ref},
		WorkflowStart:     launch,
		WorkflowDecide: WorkflowDecideParams{PromptLanguage: lang, Workspace: "/work", TreeID: testTree, PendingID: otherTree,
			ExpectedStateSeq: 2, Action: "continue", Args: WorkflowDecisionArgs{}},
		ModelRulePreview: draft,
		ModelRuleSave:    ModelRuleSaveParams{Draft: draft, PreviewRevision: indexKey},
	}
}

func TestPromptLanguageWire(t *testing.T) {
	for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
		for method, params := range promptLanguageParams(lang) {
			req := Request{testInstance, "a", method, params}
			raw := mustEncode(t, req)
			if got := mustRead(t, bytes.NewReader(raw)); !reflect.DeepEqual(got, req) {
				t.Fatalf("%s: lost %q or changed user content: %#v", method, lang, got)
			}
			if lang == "" && bytes.Contains(raw, []byte("prompt_language")) {
				t.Fatalf("%s: absent language must be omitted", method)
			}
			if lang != promptlang.ZH {
				continue
			}
			payload := string(raw[frameHeaderSize:])
			for _, invalid := range []string{`null`, `""`, `"zh-CN"`, `"en-US"`, `"ZH"`, `"system"`, `false`, `{"zh":null}`, `"zh","prompt_\u006canguage":"en"`} {
				bad := strings.Replace(payload, `"prompt_language":"zh"`, `"prompt_language":`+invalid, 1)
				if _, err := decodeFrame([]byte(bad)); err == nil {
					t.Fatalf("%s accepted %s", method, invalid)
				}
			}
		}
	}
	turn := StartTurnParams{Workspace: "/work", Input: "x"}
	req := Request{testInstance, "a", methodStartTurn, turn}
	turn.Workspace += strings.Repeat("x", MaxPayloadBytes+frameHeaderSize+len(turn.Input)-len(mustEncode(t, req)))
	req.Params = turn
	mustEncode(t, req)
	turn.PromptLanguage = promptlang.ZH
	req.Params = turn
	if _, err := EncodeFrame(req); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("language must share the ordinary frame budget: %v", err)
	}
}

type promptWriteHost struct{ modelRuleHostFixture }

func (h *promptWriteHost) accept(lang promptlang.Language) error {
	h.calls.Add(1)
	if lang != promptlang.ZH {
		return CommandError("invalid_input")
	}
	return nil
}

func (h *promptWriteHost) StartTurn(p StartTurnParams) (StartTurnResult, error) {
	return StartTurnResult{TreeID: testTree, RunID: otherTree}, h.accept(p.PromptLanguage)
}

func (h *promptWriteHost) WorkflowStart(p WorkflowStartParams) (StartTurnResult, error) {
	return StartTurnResult{TreeID: testTree, RunID: otherTree}, h.accept(p.PromptLanguage)
}

func (h *promptWriteHost) WorkflowDecide(p WorkflowDecideParams) error {
	return h.accept(p.PromptLanguage)
}

func (h *promptWriteHost) WorkflowResolveRun(WorkflowResolveRunParams) error {
	panic("unexpected workflow resolution")
}

func (h *promptWriteHost) ModelRuleSave(p ModelRuleSaveParams) (ModelRuleSaveResult, error) {
	return ModelRuleSaveResult{Receipt: ModelRuleReceipt{PreviewRevision: p.PreviewRevision, Revision: indexKey}}, h.accept(p.Draft.PromptLanguage)
}

func TestPromptLanguageWriteReceipts(t *testing.T) {
	host := &promptWriteHost{}
	caps := []string{GroupCore, GroupProfiles, GroupWorkflows}
	server := testServer(t, host, caps...)
	first, _ := inspectionClient(t, server, caps...)
	next, _ := inspectionClient(t, server, caps...)
	for i, method := range []string{methodStartTurn, WorkflowStart, WorkflowDecide, ModelRuleSave} {
		params := promptLanguageParams(promptlang.ZH)[method]
		sendClient(t, first, method, method, params)
		receipt, ok := mustClientRead(t, first).(Result)
		if !ok || receipt.RequestID != method {
			t.Fatalf("%s did not reach the host with its language", method)
		}
		for _, changed := range []promptlang.Language{promptlang.EN, ""} {
			sendClient(t, next, method, method, promptLanguageParams(changed)[method])
			mustError(t, mustClientRead(t, next), method, "request_id_conflict")
		}
		sendClient(t, next, method, method, params)
		if got := mustClientRead(t, next); !reflect.DeepEqual(got, receipt) || host.calls.Load() != int64(i+1) {
			t.Fatalf("%s changed the receipt or repeated execution: %#v", method, got)
		}
	}
}
