package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type profileUseTestHost struct {
	profileTestHost
	preflight func(context.Context, ProfilePreflightParams) (ProfilePreflightResult, error)
}

func (h *profileUseTestHost) ProfilePreflight(ctx context.Context, p ProfilePreflightParams) (ProfilePreflightResult, error) {
	h.calls.Add(1)
	return h.preflight(ctx, p)
}

func preflightParams() ProfilePreflightParams {
	return ProfilePreflightParams{
		Workspace: "/目录",
		Ref:       driver.ProfileRef{Scope: driver.ProjectScope, ProfileID: "review", Revision: indexKey},
		Parent:    &ProfilePreflightParent{TreeID: testTree, RunID: testInstance, TaskID: otherTree, AdmissionSeq: math.MaxInt64},
	}
}

func preflightResult() ProfilePreflightResult {
	return ProfilePreflightResult{
		Ref: preflightParams().Ref, Basis: "running", State: "allowed", Reason: "supported", PermissionCeiling: driver.Task,
		Selection: &HandoffSelection{Driver: "native", Provider: "local", Model: "local/vendor/model", Role: "explore",
			RequestedMode: "agent", Mode: "plan", Permission: uint8(driver.Task)},
	}
}

func TestProfileUseGatesBeforeParametersAndReceipts(t *testing.T) {
	if _, err := NewServer(testInstance, []string{AgentProfilesUse}, &profileTestHost{}); err == nil {
		t.Fatal("advertised use with CRUD only")
	}
	cli := []string{"tree", TurnSelection, TurnRules, HumanInteractions, LatestRoot}
	tui := []string{"tree", RootView, LatestRoot, ListRoots, TurnSelection, HumanInteractions, TurnHandoff, RootHistory}
	both := []string{TurnSelection, AgentProfilesUse}
	all := slices.Concat(cli, tui, []string{AgentProfilesUse, AgentProfilesRead, AgentProfilesManage, TurnDeadline, DiagnosticsLogs})
	p := preflightParams()
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
		extra               string
	}{
		{"CLI", 6, all, cli, cli, ""},
		{"TUI", 7, all, tui, tui, ""},
		{"minor", 6, all, both, []string{TurnSelection}, ""},
		{"old Core", 7, tui, both, []string{TurnSelection}, ""},
		{"CRUD only", 7, all, []string{AgentProfilesRead, AgentProfilesManage, TurnSelection}, []string{AgentProfilesRead, AgentProfilesManage, TurnSelection}, ""},
		{"logs only", 7, all, []string{DiagnosticsLogs}, []string{DiagnosticsLogs}, ""},
		{"no selection", 7, all, []string{AgentProfilesUse}, []string{AgentProfilesUse}, ""},
		{"no handoff", 7, all, both, both, `,"handoff":null`},
		{"no deadline", 7, all, both, both, `,"timeout_ms":false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &profileUseTestHost{}
			s := testServer(t, h, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
			if err != nil || !slices.Equal(c.Negotiated().Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("negotiation: %v", err)
			}
			before := wire.written
			reject := func(method string, params any, malformed ...string) {
				t.Helper()
				if err := c.Send("a", method, params); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("weak peer sent %s or returned %v", method, err)
				}
				writePeer(t, peer, mustEncode(t, Request{testInstance, "a", method, params}))
				mustError(t, readPeer(t, peer), "a", "unsupported_command")
				for _, raw := range malformed {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
			}
			if !slices.Contains(tc.want, AgentProfilesUse) {
				reject(ProfilePreflight, &p, "", "null", "[]", `{"ref":1,"ref":2}`)
			}
			turn := StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: &p.Ref}
			if tc.name == "no deadline" {
				turn.TimeoutMS = new(1)
			}
			if tc.name == "no handoff" {
				turn.Handoff = &HandoffConfirmation{Confirmed: true, BaseSeq: 1}
			}
			reject(methodStartTurn, &turn, `{"profile_ref":null`+tc.extra+`}`,
				`{"x":1,"x":2,"profile_ref":{},"\u0070rofile_ref":0`+tc.extra+`}`,
				`{"input":false,"\u0070rofile_ref":{"role":true}`+tc.extra+`}`)
			mustPing(t, c)
			if h.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejection reached host or claimed a write ID")
			}
		})
	}
}

func TestProfileStartCannotFallBackToAnOrdinaryTurn(t *testing.T) {
	h := &fakeHost{}
	s := testServer(t, h, TurnSelection)
	c, peer := inspectionClient(t, s, TurnSelection, AgentProfilesUse)
	p := StartTurnParams{Workspace: "w", Input: "task", ProfileRef: new(preflightParams().Ref)}
	writePeer(t, peer, mustEncode(t, Request{testInstance, "same", methodStartTurn, p}))
	mustError(t, readPeer(t, peer), "same", "unsupported_command")
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("unaware host started an ordinary turn")
	}
	p.ProfileRef = nil
	sendClient(t, c, "same", methodStartTurn, p)
	if _, ok := mustClientRead(t, c).(Result); !ok || h.calls.Load() != 1 {
		t.Fatal("rejection affected an ordinary turn")
	}
}

func TestProfileUseStrictReferencesAndParentIdentity(t *testing.T) {
	p := preflightParams()
	req := Request{testInstance, "a", ProfilePreflight, &p}
	wire := mustEncode(t, req)
	if !reflect.DeepEqual(mustRead(t, bytes.NewReader(wire)).(Request).Params, p) ||
		!bytes.Contains(wire, []byte(`"admission_seq":"9223372036854775807"`)) {
		t.Fatal("lost parent identity")
	}
	p.Ref.ProfileID = "../id"
	for _, frame := range []Request{
		{testInstance, "a", ProfilePreflight, p},
		{testInstance, "a", methodStartTurn, StartTurnParams{Workspace: "w", Input: "i", ProfileRef: &p.Ref}},
	} {
		if got := mustRead(t, bytes.NewReader(mustEncode(t, frame))); !reflect.DeepEqual(got, frame) {
			t.Fatalf("changed profile reference: %#v", got)
		}
	}
	for _, arg := range []any{(*ProfilePreflightParams)(nil), ProfileGetParams{}, json.RawMessage("{}")} {
		if _, err := EncodeFrame(Request{testInstance, "a", ProfilePreflight, arg}); err == nil {
			t.Fatal("accepted unrelated parameter type")
		}
	}
	p.Parent.TaskID = "\xff"
	requireInvalidFrameUTF8(t, req)
	p.Ref.ProfileID = "\xff"
	requireInvalidFrameUTF8(t, Request{testInstance, "a", methodStartTurn, StartTurnParams{ProfileRef: &p.Ref}})

	ref := `{"scope":"project","profile_id":"review","revision":"` + indexKey + `"}`
	prefix := `{"workspace":"/w","ref":` + ref
	parent := fmt.Sprintf(`,"parent":{"tree_id":%q,"run_id":%q,"task_id":%q,"admission_seq":`, testTree, testInstance, otherTree)
	valid := prefix + parent + `"1"}}`
	bad := map[string][]string{
		ProfilePreflight: {"", "null", "[]", "{}", prefix + `,"parent":null}`, prefix + `,"parent":{}}`,
			strings.Replace(valid, "/w", `\ud800`, 1), strings.Replace(valid, "/w", " ", 1), strings.Replace(valid, "/w", `\u0000`, 1),
			strings.Replace(valid, testInstance, "short", 1), strings.Replace(valid, otherTree, strings.ToUpper(otherTree), 1),
			strings.Replace(valid, "tree_id", "TreeID", 1), strings.Replace(valid, `"run_id"`, `"run_id":"x","run_id"`, 1)},
		methodStartTurn: {`{"workspace":"w","input":"i","profile_ref":null,"profile_ref":` + ref + `}`,
			`{"workspace":"w","input":"i","timeout_ms":0,"profile_ref":` + ref + `}`,
			`{"workspace":"w","input":"i","handoff":null,"profile_ref":` + ref + `}`},
	}
	for _, v := range []string{"1", "null", `"0"`, `"01"`, `"+1"`, `"-1"`, `" 1"`, `"9223372036854775808"`} {
		bad[ProfilePreflight] = append(bad[ProfilePreflight], prefix+parent+v+`}}`)
	}
	for _, extra := range []string{`"selection":{}`, `"permission":1`, `"effective_permission":1`, `"permission_ceiling":15`, `"driver":"native"`} {
		bad[ProfilePreflight] = append(bad[ProfilePreflight], prefix+`,`+extra+`}`, prefix+parent+`"1",`+extra+`}}`)
	}
	for _, r := range []string{"null", "[]", "{}", strings.Replace(ref, "project", "unknown", 1),
		strings.Replace(ref, "review", `../id\u0000`, 1), strings.Replace(ref, indexKey, strings.Repeat("F", 64), 1),
		strings.Replace(ref, "scope", "Scope", 1), `{"\u0073cope":"global",` + ref[1:], `{"initial_prompt":"private",` + ref[1:]} {
		bad[ProfilePreflight] = append(bad[ProfilePreflight], `{"workspace":"w","ref":`+r+`}`)
		bad[methodStartTurn] = append(bad[methodStartTurn], `{"workspace":"w","input":"i","profile_ref":`+r+`}`)
	}
	h := &profileUseTestHost{}
	caps := []string{AgentProfilesUse, TurnSelection, TurnDeadline, TurnHandoff}
	s := testServer(t, h, caps...)
	for method, cases := range bad {
		for _, raw := range cases {
			frame := framedPayload(logsRequestPayload(testInstance, method, raw))
			if _, err := ReadFrame(bytes.NewReader(frame)); err == nil {
				t.Fatalf("accepted %s %s", method, raw)
			}
			_, peer := inspectionClient(t, s, caps...)
			writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			writePeer(t, peer, frame)
			mustError(t, readPeer(t, peer), "", "protocol_error")
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("malformed request reached host or write table")
	}
}

func TestProfilePreflightReadOnlyAndBoundToReference(t *testing.T) {
	p := preflightParams()
	allowed := preflightResult()
	pending := ProfilePreflightResult{Ref: p.Ref, Basis: "prospective", State: "conditional", Reason: "parent_required"}
	blocked := ProfilePreflightResult{Ref: p.Ref, Basis: "running", State: "blocked", Reason: "modality_unsupported"}
	checkout := allowed
	checkout.State, checkout.Reason = "conditional", "worktree_checkout_required"
	wrong := allowed
	wrong.Ref.Revision = indexOther
	cases := []ProfilePreflightResult{allowed, pending, blocked, checkout, wrong}
	h := &profileUseTestHost{}
	h.preflight = func(_ context.Context, got ProfilePreflightParams) (ProfilePreflightResult, error) {
		want := p
		want.NoProfileCandidates, want.NoAntigravity = true, true
		if !reflect.DeepEqual(got, want) {
			t.Error("preflight changed the parent admission")
		}
		return cases[h.calls.Load()-1], nil
	}
	s := testServer(t, h, AgentProfilesUse)
	c, _ := inspectionClient(t, s, AgentProfilesUse)
	for i, want := range cases {
		if i == 1 {
			p.Parent = nil
		}
		if i == 3 {
			p = preflightParams()
		}
		sendClient(t, c, "same", ProfilePreflight, &p)
		got := mustClientRead(t, c)
		if want.Ref != p.Ref {
			mustError(t, got, "same", "invalid_result")
			continue
		}
		if !reflect.DeepEqual(got, Result{"same", want}) {
			t.Fatalf("preflight got %#v", got)
		}
	}
	if h.calls.Load() != int64(len(cases)) || len(s.writes) != 0 {
		t.Fatal("preflight used write receipts")
	}
}

func TestProfilePreflightEndsWithItsConnection(t *testing.T) {
	entered := make(chan struct{})
	stopped := make(chan error, 1)
	h := &profileUseTestHost{preflight: func(ctx context.Context, _ ProfilePreflightParams) (ProfilePreflightResult, error) {
		close(entered)
		<-ctx.Done()
		stopped <- ctx.Err()
		return ProfilePreflightResult{}, ctx.Err()
	}}
	s := testServer(t, h, AgentProfilesUse)
	c, _ := inspectionClient(t, s, AgentProfilesUse)
	sendClient(t, c, "query", ProfilePreflight, preflightParams())
	awaitValue(t, entered)
	mustPing(t, c)
	_ = c.Close()
	if awaitValue(t, stopped) != context.Canceled || len(s.writes) != 0 {
		t.Fatal("disconnected preflight survived as a write")
	}
}

func TestProfilePreflightStrictResultsAndFrameBudget(t *testing.T) {
	v := preflightResult()
	id := strings.Repeat("x", maxRequestID)
	raw := mustEncode(t, Result{id, &v})
	body := string(raw[frameHeaderSize:])
	for _, bad := range [][2]string{
		{"running", "saved"}, {"allowed", "blocked"}, {"supported", "private-marker"},
		{"local/vendor/model", "local/C:/private"}, {"local/vendor/model", "local/{env:API_KEY}"},
		{`"permission_ceiling":8`, `"permission_ceiling":16`}, {`"effective_permission":8`, `"effective_permission":1`},
		{`"driver":"native"`, `"driver":"native","backend_ref":""`}, {`"role":"explore"`, `"role":"explore","role":"general"`},
		{"local/vendor/model", "other/model"}, {"local/vendor/model", `local/\ud800`}, {"local/vendor/model", "local/../secret"},
		{`"ref":`, `"initial_prompt":"private-marker","ref":`}, {`"selection":`, `"selection":null,"selection":`},
	} {
		if _, err := decodeFrame([]byte(strings.Replace(body, bad[0], bad[1], 1))); err == nil {
			t.Fatalf("accepted %s", bad[1])
		}
	}
	for _, reason := range []string{"unknown_driver", "strict_plan_unsupported", "permission_unsupported", "worktree_nested_forbidden",
		"worktree_invalid_repository", "config_error", "rules_error", "modality_unsupported"} {
		blocked := ProfilePreflightResult{Ref: v.Ref, Basis: "prospective", State: "blocked", Reason: reason}
		mustEncode(t, Result{id, blocked})
	}
	missing := v
	missing.Selection = nil
	invalid := preflightResult()
	invalid.Selection.BackendRef = "private-marker"
	for _, bad := range []ProfilePreflightResult{missing, invalid, {Ref: v.Ref, Basis: "running", State: "conditional", Reason: "worktree_checkout_required"}} {
		if _, err := EncodeFrame(Result{id, bad}); err == nil {
			t.Fatal("accepted inconsistent profile result")
		}
	}
	for _, frame := range []Frame{Result{id, v}, Request{testInstance, id, ProfilePreflight, preflightParams()},
		Request{testInstance, id, methodStartTurn, StartTurnParams{Workspace: "w", Input: "i", ProfileRef: &v.Ref}}} {
		b := mustEncode(t, frame)
		atLimit := append(b[frameHeaderSize:], bytes.Repeat([]byte(" "), MaxPayloadBytes-len(b))...)
		if _, err := decodeFrame(atLimit); err != nil {
			t.Fatal(err)
		}
		if _, err := decodeFrame(append(atLimit, ' ')); !errors.Is(err, ErrFrameSize) {
			t.Fatalf("accepted frame over limit: %v", err)
		}
	}
	v.Selection.Model = "local/" + strings.Repeat("&", MaxPayloadBytes/6)
	h := &profileUseTestHost{preflight: func(context.Context, ProfilePreflightParams) (ProfilePreflightResult, error) { return v, nil }}
	c, _ := inspectionClient(t, testServer(t, h, AgentProfilesUse), AgentProfilesUse)
	sendClient(t, c, id, ProfilePreflight, preflightParams())
	mustError(t, mustClientRead(t, c), id, "receipt_too_large")
}

func TestProfileStartSignsWholeReferenceAndComposesOptions(t *testing.T) {
	ref := preflightParams().Ref
	h := &profileUseTestHost{}
	h.start = func(p StartTurnParams) (StartTurnResult, error) {
		if p.ProfileRef == nil || *p.ProfileRef != ref {
			t.Error("profile ref omitted or changed")
		}
		if p.Input == "combined" && (p.TimeoutMS == nil || *p.TimeoutMS != 42 || p.Handoff == nil || !p.Handoff.Confirmed) {
			t.Error("profile dropped other turn options")
		}
		return StartTurnResult{TreeID: testTree, RunID: otherTree}, nil
	}
	caps := []string{TurnSelection, AgentProfilesUse, TurnDeadline, TurnHandoff}
	s := testServer(t, h, caps...)
	p := StartTurnParams{Workspace: "/private", Input: "task", ProfileRef: &ref}
	for range 2 {
		c, _ := inspectionClient(t, s, TurnSelection, AgentProfilesUse)
		sendClient(t, c, "same", methodStartTurn, p)
		if got := mustClientRead(t, c); got != (Result{"same", StartTurnResult{testTree, otherTree}}) {
			t.Fatalf("wrong receipt: %v", got)
		}
	}
	c, _ := inspectionClient(t, s, caps...)
	for _, change := range []*driver.ProfileRef{nil,
		{Scope: driver.GlobalScope, ProfileID: ref.ProfileID, Revision: ref.Revision},
		{Scope: ref.Scope, ProfileID: "another", Revision: ref.Revision},
		{Scope: ref.Scope, ProfileID: ref.ProfileID, Revision: indexOther},
	} {
		other := p
		other.ProfileRef = change
		sendClient(t, c, "same", methodStartTurn, other)
		mustError(t, mustClientRead(t, c), "same", "request_id_conflict")
	}
	p.Input, p.TimeoutMS, p.Handoff = "combined", new(42), &HandoffConfirmation{Confirmed: true, BaseSeq: 1, Body: "summary"}
	sendClient(t, c, "extra", methodStartTurn, &p)
	if _, ok := mustClientRead(t, c).(Result); !ok || h.calls.Load() != 2 || len(s.writes) != 2 {
		t.Fatal("wrong write count or composed gates")
	}
}

func TestProfileUseStripsHostDiagnosticsBeforeRetention(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{testRulesDetail{CommandError("rules_error"), "/private/marker"}, "rules_error"},
		{fmt.Errorf("private-marker: %w", driver.ProfileConflict), "profile_conflict"},
		{driver.ModalityUnsupported, "modality_unsupported"}, {driver.StrictPlanUnsupported, "strict_plan_unsupported"},
		{CommandError("private-marker"), "command_failed"}, {errors.New("private-marker"), "command_failed"},
	} {
		h := &profileUseTestHost{preflight: func(context.Context, ProfilePreflightParams) (ProfilePreflightResult, error) {
			return ProfilePreflightResult{}, tc.err
		}}
		h.start = func(StartTurnParams) (StartTurnResult, error) { return StartTurnResult{}, tc.err }
		caps := []string{TurnSelection, AgentProfilesUse, TurnRules}
		s := testServer(t, h, caps...)
		p := preflightParams()
		for _, method := range []string{ProfilePreflight, methodStartTurn, methodStartTurn} {
			c, peer := inspectionClient(t, s, caps...)
			var arg any = p
			if method == methodStartTurn {
				arg = StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: &p.Ref}
			}
			sendClient(t, c, "same", method, arg)
			if got := readPeer(t, peer); got != (Error{RequestID: "same", Code: tc.code}) {
				t.Fatalf("unsafe error from %s: %#v", method, got)
			}
		}
		r := s.writes["same"]
		if h.calls.Load() != 2 || len(s.writes) != 1 || len(r.bytes) > maxReceiptBytes || r.detailedBytes != nil {
			t.Fatal("unsafe or repeated write")
		}
	}
}
