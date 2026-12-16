package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type profileTestHost struct {
	workspaceIndexTestHost
	latestRootHost
	handoffHost
	logsHost
	list  func(context.Context, ProfilesListParams) (ProfilesListResult, error)
	get   func(ProfileGetParams) (ProfileGetResult, error)
	write func(context.Context, any) (ProfileWriteResult, error)
}

func (h *profileTestHost) ProfilesList(ctx context.Context, p ProfilesListParams) (ProfilesListResult, error) {
	h.calls.Add(1)
	return h.list(ctx, p)
}

func (h *profileTestHost) ProfileGet(_ context.Context, p ProfileGetParams) (ProfileGetResult, error) {
	h.calls.Add(1)
	return h.get(p)
}

func (h *profileTestHost) ProfileSave(ctx context.Context, p ProfileSaveParams) (ProfileWriteResult, error) {
	h.calls.Add(1)
	return h.write(ctx, p)
}

func (h *profileTestHost) ProfileArchive(ctx context.Context, p ProfileArchiveParams) (ProfileWriteResult, error) {
	h.calls.Add(1)
	return h.write(ctx, p)
}

func (h *profileTestHost) ProfileDelete(ctx context.Context, p ProfileDeleteParams) (ProfileWriteResult, error) {
	h.calls.Add(1)
	return h.write(ctx, p)
}

const profileBody = `{"schema_version":1,"profile_id":"review","display_name":"审查","state":"active","kind":"planet","role":"reviewer","initial_prompt":"private-marker\r\n🌟","binding":{"slot":"default"},"mode":"plan","permission_ceiling":[],"worktree":"inherit"}`

func testProfile(t *testing.T, scope driver.Scope, state agentprofile.State) ProfileGetResult {
	t.Helper()
	p, err := agentprofile.Decode([]byte(profileBody))
	if err != nil {
		t.Fatal(err)
	}
	p.State = state
	ref, err := p.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	return ProfileGetResult{Scope: scope, Revision: ref.Revision, Profile: p}
}

func TestProfilesIndependentGatesBeforeParams(t *testing.T) {
	both := []string{AgentProfilesRead, AgentProfilesManage}
	for _, cap := range both {
		if _, err := NewServer(testInstance, []string{cap}, &fakeHost{}); err == nil {
			t.Fatalf("advertised %s without host", cap)
		}
	}
	cli := []string{"tree", TurnSelection, TurnRules, HumanInteractions, LatestRoot}
	tui := []string{"tree", RootView, LatestRoot, ListRoots, TurnSelection, HumanInteractions, TurnHandoff, RootHistory}
	all := slices.Concat(cli, tui, both, []string{DiagnosticsLogs})
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
	}{
		{"CLI", 6, all, cli, cli},
		{"TUI", 7, all, tui, tui},
		{"old minor", 6, all, both, nil},
		{"old Core", 7, tui, both, nil},
		{"read only Core", 7, both[:1], both, both[:1]},
		{"manage only", 7, all, both[1:], both[1:]},
		{"logs only", 7, all, []string{DiagnosticsLogs}, []string{DiagnosticsLogs}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &profileTestHost{}
			s := testServer(t, h, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
			if err != nil || !slices.Equal(c.Negotiated().Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("negotiation: %v", err)
			}
			for _, method := range []string{ProfilesList, ProfileGet, ProfileSave, ProfileArchive, ProfileDelete} {
				if slices.Contains(tc.want, profileCapability(method)) {
					continue
				}
				before := wire.written
				if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("ungated %s: %v", method, err)
				}
				for _, raw := range []string{"", "null", "[]", `{"scope":1,"scope":2}`} {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
				if method == ProfileDelete {
					target := ProfileDeleteParams{Scope: driver.GlobalScope, ProfileID: "review", ExpectedRevision: indexKey}
					writePeer(t, peer, mustEncode(t, Request{testInstance, "forced", method, target}))
					mustError(t, readPeer(t, peer), "forced", "unsupported_command")
				}
			}
			mustPing(t, c)
			if h.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejection reached host or reserved a receipt")
			}
		})
	}
}

func TestProfilesStrictParams(t *testing.T) {
	h := &profileTestHost{}
	s := testServer(t, h, AgentProfilesRead, AgentProfilesManage)
	for _, req := range []Request{
		{testInstance, "a", ProfilesList, ProfilesListParams{Workspace: "/w", AfterID: "../id", Limit: ProfilesListLimit}},
		{testInstance, "a", ProfileGet, ProfileGetParams{Workspace: "/w", ProfileID: "Review"}},
	} {
		requireFrameRoundTrip(t, req, req)
	}
	const global = `"scope":"global","profile_id":"review"`
	const create = global + `,"expected_revision":"absent"`
	const save = `{` + create + `,"profile":` + profileBody + `}`
	badSave := []string{`{` + create + `}`, strings.Replace(save, "review", "other", 1),
		strings.Replace(save, `"absent"`, `"bad"`, 1), strings.Replace(save, "global", "project", 1),
		strings.Replace(save, `"scope":"global"`, `"workspace":"/w"`, 1),
		strings.Replace(save, "private-marker", strings.Repeat("x", agentprofile.MaxProfileBytes), 1)}
	for _, extra := range []string{`"scope":"global"`, `"revision":"absent"`, `"env":{}`, `"apiKey":"secret"`, `"\u0072ole":"web"`} {
		badSave = append(badSave, strings.Replace(save, `"schema_version"`, extra+`,"schema_version"`, 1))
	}
	for method, bad := range map[string][]string{
		ProfilesList: {`{}`, `{"scope":"workspace"}`, `{"workspace":""}`, `{"workspace":"\ud800"}`,
			`{"scope":"global","workspace":""}`, `{"workspace":"/w","scope":""}`, `{"scope":"global","after_id":""}`,
			`{"workspace":"/w","limit":0}`, `{"workspace":"/w","limit":51}`, `{"workspace":"/w","after_id":"../id\n"}`},
		ProfileGet: {`{"profile_id":"review"}`, `{"workspace":"/w","profile_id":"Review\u0000"}`, `{` + global + `,"scope":"global"}`,
			`{"scope":"effective","workspace":"/w","profile_id":"review"}`, `{` + create + `}`},
		ProfileSave:    badSave,
		ProfileArchive: {`{` + create + `}`, `{` + global + `}`, `{` + global + `,"expected_revision":"` + strings.Repeat("A", 64) + `"}`},
		ProfileDelete: {`{` + create + `}`, `{"workspace":"/w","profile_id":"review","expected_revision":"` + indexKey + `"}`,
			`{` + global + `,"expected_revision":"` + indexKey + `","profile":{} }`},
	} {
		for _, params := range append(bad, "", "null", "[]") {
			raw := framedPayload(logsRequestPayload(testInstance, method, params))
			if _, err := ReadFrame(bytes.NewReader(raw)); err == nil {
				t.Fatalf("decoded malformed %s", method)
			}
			_, peer := inspectionClient(t, s, AgentProfilesRead, AgentProfilesManage)
			writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, params)))
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			writePeer(t, peer, raw)
			mustError(t, readPeer(t, peer), "", "protocol_error")
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("bad parameters reached host or registered a write")
	}
	requireInvalidFrameUTF8(t, Request{testInstance, "a", ProfileGet, ProfileGetParams{Workspace: "\xff", ProfileID: "review"}})
	for _, p := range []any{ProfileDeleteParams{}, (*ProfileSaveParams)(nil), json.RawMessage("{}")} {
		if _, err := EncodeFrame(Request{testInstance, "a", ProfileSave, p}); err == nil {
			t.Fatal("accepted wrong save type")
		}
	}
}

func TestProfilesReadActiveArchivedAndShadowed(t *testing.T) {
	active := testProfile(t, driver.ProjectScope, agentprofile.Active)
	archived := testProfile(t, driver.WorkspaceScope, agentprofile.Archived)
	visible := ProfileSummary{ProfileID: "review", Scope: active.Scope, Revision: active.Revision, State: agentprofile.Active,
		DisplayName: "审查", Shadows: []driver.Scope{driver.GlobalScope}}
	hidden := ProfileSummary{ProfileID: "review", Scope: driver.GlobalScope, Revision: active.Revision, State: agentprofile.Active,
		DisplayName: "审查", ShadowedBy: driver.ProjectScope}
	inactive := ProfileSummary{ProfileID: "review", Scope: archived.Scope, Revision: archived.Revision, State: agentprofile.Archived, DisplayName: "审查"}
	h := &profileTestHost{
		list: func(_ context.Context, p ProfilesListParams) (ProfilesListResult, error) {
			if p.Limit != 50 || p.Workspace != "/w" {
				t.Error("wrong default limit or workspace")
			}
			row := map[driver.Scope]ProfileSummary{"": visible, driver.WorkspaceScope: inactive, driver.GlobalScope: hidden}[p.Scope]
			return ProfilesListResult{Profiles: []ProfileSummary{row}}, nil
		},
		get: func(p ProfileGetParams) (ProfileGetResult, error) {
			if p.Scope == driver.WorkspaceScope || p.Workspace == "/archived" {
				return archived, nil
			}
			return active, nil
		},
	}
	s := testServer(t, h, AgentProfilesRead, DiagnosticsLogs)
	c, peer := inspectionClient(t, s, AgentProfilesRead, DiagnosticsLogs)
	sendConfigRaw(t, peer, testInstance, LogsQuery, "null")
	mustError(t, readPeer(t, peer), "a", "diagnostics_connection_required")
	for scope, want := range map[driver.Scope]ProfileSummary{"": visible, driver.WorkspaceScope: inactive, driver.GlobalScope: hidden} {
		sendClient(t, c, "same", ProfilesList, &ProfilesListParams{Workspace: "/w", Scope: scope})
		got := mustClientRead(t, c)
		if !reflect.DeepEqual(got, Result{"same", ProfilesListResult{Profiles: []ProfileSummary{want}}}) ||
			bytes.Contains(mustEncode(t, got), []byte("initial_prompt")) {
			t.Fatal("wrong profile metadata")
		}
	}
	for scope, want := range map[driver.Scope]ProfileGetResult{"": active, driver.WorkspaceScope: archived} {
		sendClient(t, c, "same", ProfileGet, ProfileGetParams{Workspace: "/w", Scope: scope, ProfileID: "review"})
		if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{"same", want}) {
			t.Fatal("wrong template or revision")
		}
	}
	for _, p := range []ProfileGetParams{{Workspace: "/w", ProfileID: "other"}, {Scope: driver.GlobalScope, ProfileID: "review"},
		{Workspace: "/archived", ProfileID: "review"}} {
		sendClient(t, c, "same", ProfileGet, p)
		mustError(t, mustClientRead(t, c), "same", "invalid_result")
	}
	if len(s.writes) != 0 {
		t.Fatal("queries occupied receipts")
	}
	active.Revision = indexKey
	hidden.Shadows = []driver.Scope{driver.GlobalScope}
	inactive.ShadowedBy = driver.ProjectScope
	invalid := func(rows ...ProfileSummary) ProfilesListResult { return ProfilesListResult{Profiles: rows} }
	for _, value := range []any{active, invalid(visible, visible), invalid(hidden), invalid(inactive),
		ProfilesListResult{Profiles: []ProfileSummary{visible}, Truncated: true, NextAfterID: "other"}} {
		if _, err := EncodeFrame(Result{"a", value}); err == nil {
			t.Fatal("accepted inconsistent profile metadata")
		}
	}
}

func TestProfilesPageBudgetAndStrictResults(t *testing.T) {
	id := strings.Repeat("x", maxRequestID)
	var rows []ProfileSummary
	for i := range 12 {
		rows = append(rows, ProfileSummary{Scope: driver.GlobalScope, ProfileID: fmt.Sprintf("p%02d", i),
			DisplayName: strings.Repeat("&", 20000), State: agentprofile.Active, Revision: indexKey})
	}
	h := &profileTestHost{list: func(_ context.Context, p ProfilesListParams) (ProfilesListResult, error) {
		if p.Scope != driver.GlobalScope || p.Workspace != "" {
			t.Error("wrong global query")
		}
		first := 0
		for first < len(rows) && rows[first].ProfileID <= p.AfterID {
			first++
		}
		return ProfilesListResult{Profiles: rows[first:]}, nil
	}}
	s := testServer(t, h, AgentProfilesRead)
	c, _ := inspectionClient(t, s, AgentProfilesRead)
	p := ProfilesListParams{Scope: driver.GlobalScope}
	sendClient(t, c, id, ProfilesList, p)
	first := mustClientRead(t, c).(Result).Value.(ProfilesListResult)
	if !first.Truncated || len(first.Profiles) != 8 || first.NextAfterID != "p07" || len(mustEncode(t, Result{id, first})) > MaxPayloadBytes {
		t.Fatal("escaped page exceeded its frame or lost its cursor")
	}
	p.AfterID = first.NextAfterID
	sendClient(t, c, id, ProfilesList, p)
	last := mustClientRead(t, c).(Result).Value.(ProfilesListResult)
	if last.Truncated || last.NextAfterID != "" || !reflect.DeepEqual(slices.Concat(first.Profiles, last.Profiles), rows) {
		t.Fatal("truncated page skipped or repeated rows")
	}
	p.Limit = 1
	sendClient(t, c, id, ProfilesList, p)
	mustError(t, mustClientRead(t, c), id, "invalid_result")

	deleted := ProfileWriteResult{ProfileWrite: ProfileWriteReceipt{Scope: driver.GlobalScope, ProfileID: "review", Revision: ProfileAbsent}}
	for limit, v := range map[int]any{MaxPayloadBytes: ProfilesListResult{}, maxReceiptBytes: deleted} {
		raw := mustEncode(t, Result{id, v})
		atLimit := append(raw[frameHeaderSize:], bytes.Repeat([]byte(" "), limit-len(raw))...)
		if _, err := decodeFrame(atLimit); err != nil {
			t.Fatal(err)
		}
		if _, err := decodeFrame(append(atLimit, ' ')); !errors.Is(err, ErrFrameSize) {
			t.Fatalf("accepted frame exceeding %d bytes with header: %v", limit, err)
		}
	}
	const write = `"profile_write":{"scope":"global","profile_id":"review","revision":"absent"`
	for _, fields := range []string{
		`"profiles":null,"truncated":false`, `"profiles":[],"truncated":false,"next_after_id":""`,
		`"profiles":[],"truncated":false,"initial_prompt":"private"`, `"profiles":[],"truncated":true,"next_after_id":"review"`,
		write + `,"state":""}`, write + `,"state":"archived"}`, write + `,"profile_id":"review"}`,
		write + `,"initial_prompt":"private"}`, `"profile":` + profileBody + `,"scope":"global","revision":"` + indexKey + `"`,
	} {
		if _, err := decodeFrame([]byte(`{"kind":"result","request_id":"a","value":{` + fields + `}}`)); err == nil {
			t.Fatal("malformed profile result accepted")
		}
	}
}

func TestProfilesReadCancellationAndPrivateErrors(t *testing.T) {
	entered := make(chan struct{})
	stopped := make(chan error, 1)
	h := &profileTestHost{
		list: func(ctx context.Context, _ ProfilesListParams) (ProfilesListResult, error) {
			close(entered)
			<-ctx.Done()
			stopped <- ctx.Err()
			return ProfilesListResult{}, ctx.Err()
		},
		get: func(ProfileGetParams) (ProfileGetResult, error) {
			return ProfileGetResult{}, testRulesDetail{CommandError("storage_error"), "private-marker"}
		},
	}
	s := testServer(t, h, AgentProfilesRead, TurnRules)
	c, peer := inspectionClient(t, s, AgentProfilesRead, TurnRules)
	sendClient(t, c, "read", ProfilesList, ProfilesListParams{Workspace: "/w"})
	awaitValue(t, entered)
	mustPing(t, c)
	sendClient(t, c, "get", ProfileGet, ProfileGetParams{Scope: driver.GlobalScope, ProfileID: "review"})
	if got := readPeer(t, peer); got != (Error{RequestID: "get", Code: "storage_error"}) {
		t.Fatal("host detail leaked")
	}
	_ = c.Close()
	if awaitValue(t, stopped) != context.Canceled || len(s.writes) != 0 {
		t.Fatal("read survived its connection")
	}
}

func TestProfilesPendingSaveRecoversCanonicalReceipt(t *testing.T) {
	v := testProfile(t, driver.GlobalScope, agentprofile.Active)
	p := ProfileSaveParams{Scope: v.Scope, ProfileID: v.Profile.ProfileID, ExpectedRevision: ProfileAbsent, Profile: v.Profile, NoProfileCandidates: true}
	result := ProfileWriteResult{ProfileWrite: ProfileWriteReceipt{Scope: p.Scope, ProfileID: p.ProfileID, Revision: v.Revision, State: v.Profile.State}}
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	h := &profileTestHost{write: func(ctx context.Context, got any) (ProfileWriteResult, error) {
		if !reflect.DeepEqual(got, p) {
			t.Error("save did not receive the normalized template")
		}
		entered <- ctx
		<-release
		return result, ctx.Err()
	}}
	s := testServer(t, h, AgentProfilesManage)
	peer, done := startPeer(t, s, nil)
	first, err := NewClient(peer, Hello{Major: 1, Minor: 7, Capabilities: []string{AgentProfilesManage}})
	if err != nil {
		t.Fatal(err)
	}
	sendConfigRaw(t, peer, testInstance, ProfileSave, `{"profile":`+profileBody+`,"expected_revision":"absent","profile_id":"review","scope":"global"}`)
	ctx := awaitValue(t, entered)
	_ = first.Close()
	awaitValue(t, done)
	if ctx.Err() != nil {
		t.Fatal("disconnect cancelled the pending write")
	}
	retry, _ := inspectionClient(t, s, AgentProfilesManage)
	sendClient(t, retry, "a", ProfileSave, &p)
	mustPing(t, retry)
	conflict, _ := inspectionClient(t, s, AgentProfilesManage)
	changed := p
	changed.Profile.InitialPrompt = "changed"
	for _, other := range []struct {
		method string
		params any
	}{
		{ProfileSave, changed},
		{ProfileDelete, ProfileDeleteParams{Scope: p.Scope, ProfileID: p.ProfileID, ExpectedRevision: v.Revision}},
		{methodCancelRun, RunParams{TreeID: testTree, RunID: otherTree}},
	} {
		sendClient(t, conflict, "a", other.method, other.params)
		mustError(t, mustClientRead(t, conflict), "a", "request_id_conflict")
	}
	finish()
	want := Result{RequestID: "a", Value: result}
	if got := mustClientRead(t, retry); got != want {
		t.Fatal("lost pending receipt")
	}
	sendClient(t, conflict, "a", ProfileSave, p)
	if got := mustClientRead(t, conflict); got != want || h.calls.Load() != 1 || len(s.writes) != 1 {
		t.Fatal("changed receipt or repeated write")
	}
	r := s.writes["a"]
	if len(r.bytes) > 1024 || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil || bytes.Contains(r.bytes, []byte("private-marker")) {
		t.Fatal("unsafe save receipt")
	}
}

func TestProfilesRejectWrongOutcomeAndStripDiagnostics(t *testing.T) {
	v := testProfile(t, driver.ProjectScope, agentprofile.Active)
	p := ProfileSaveParams{Workspace: "/private", Scope: v.Scope, ProfileID: v.Profile.ProfileID, ExpectedRevision: indexKey, Profile: v.Profile}
	base := ProfileWriteReceipt{Scope: p.Scope, ProfileID: p.ProfileID, Revision: v.Revision, State: v.Profile.State}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{testRulesDetail{CommandError("profile_conflict"), "private-marker"}, "profile_conflict"},
		{fmt.Errorf("private-marker: %w", driver.PermissionEscalation), "permission_escalation"},
		{CommandError("private-marker"), "command_failed"}, {errors.New("private-marker"), "command_failed"},
	} {
		h := &profileTestHost{write: func(context.Context, any) (ProfileWriteResult, error) {
			return ProfileWriteResult{}, tc.err
		}}
		s := testServer(t, h, AgentProfilesManage, TurnRules)
		for range 2 {
			c, peer := inspectionClient(t, s, AgentProfilesManage, TurnRules)
			sendClient(t, c, "a", ProfileSave, p)
			if got := readPeer(t, peer); got != (Error{RequestID: "a", Code: tc.code}) {
				t.Fatal("untrusted error crossed the receipt boundary")
			}
		}
		if h.calls.Load() != 1 || s.writes["a"].detailedBytes != nil {
			t.Fatal("retained detail or retried a rejected write")
		}
	}
	h := &profileTestHost{write: func(_ context.Context, params any) (ProfileWriteResult, error) {
		r := base
		if _, ok := params.(ProfileSaveParams); ok {
			r.Revision = indexKey
		}
		return ProfileWriteResult{ProfileWrite: r}, nil
	}}
	c, _ := inspectionClient(t, testServer(t, h, AgentProfilesManage), AgentProfilesManage)
	archive := ProfileArchiveParams{Workspace: p.Workspace, Scope: p.Scope, ProfileID: p.ProfileID, ExpectedRevision: v.Revision}
	for method, params := range map[string]any{ProfileSave: p, ProfileArchive: archive, ProfileDelete: ProfileDeleteParams(archive)} {
		sendClient(t, c, method, method, params)
		mustError(t, mustClientRead(t, c), method, "invalid_result")
	}
}
