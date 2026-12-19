package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
)

type sessionManageTestHost struct {
	workspaceIndexTestHost
	logsHost
	write func(context.Context, any) error
}

func (h *sessionManageTestHost) RenameRoot(ctx context.Context, p RenameRootParams) error {
	h.calls.Add(1)
	return h.write(ctx, p)
}

func (h *sessionManageTestHost) DeleteRoot(ctx context.Context, p DeleteRootParams) error {
	h.calls.Add(1)
	return h.write(ctx, p)
}

func TestSessionManageNegotiationBeforeParams(t *testing.T) {
	if s, err := NewServer(testInstance, ModePersistent, []string{GroupCore}, struct{ Host }{}, ipcTestStore(t)); err == nil || s != nil {
		t.Fatal("session_manage advertised without its host")
	}
	other := []string{GroupProfiles}
	all := []string{GroupProfiles, GroupCore, GroupDiagnostics}
	for _, tc := range []struct {
		name                string
		server, offer, want []string
	}{
		{"client lacks group", all, other, other},
		{"server lacks group", other, all[:2], other},
		{"diagnostics only", all, []string{GroupDiagnostics}, []string{GroupDiagnostics}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &struct {
				sessionManageTestHost
				latestRootHost
				handoffHost
				taskCancelHost
				taskHistoryHost
			}{}
			s := testServer(t, h, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			if ack := c.Negotiated(); ack.Minor != ProtocolMinor || ack.Major != ProtocolMajor || ack.InstanceID != testInstance ||
				!slices.Equal(ack.Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("unexpected handshake: %+v", ack)
			}
			before := wire.written
			for _, method := range []string{RenameRoot, DeleteRoot} {
				if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("ungated %s: %v, wrote %d bytes", method, err, wire.written-before)
				}
				for _, raw := range []string{"", "null", "[]", `{"title":1,"title":2}`} {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
			}
			mustPing(t, c)
			if h.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("gate failure executed or registered a write")
			}
		})
	}
}

func TestSessionManageStrictWire(t *testing.T) {
	rename := RenameRootParams{"/目录", testTree, math.MaxInt64, strings.Repeat("🌟", 64)}
	remove := DeleteRootParams{"/目录", testTree, math.MaxInt64}
	archive := SetRootArchivedParams{"/目录", testTree, math.MaxInt64, false}
	pin := SetRootPinnedParams{"/目录", testTree, math.MaxInt64, false}
	resolve := ResolveRootRunParams{"/目录", testTree, math.MaxInt64, "cancelled", true}
	for _, tc := range []struct {
		method                       string
		params, want, wrong, missing any
	}{
		{RenameRoot, &rename, rename, remove, (*RenameRootParams)(nil)},
		{DeleteRoot, &remove, remove, rename, (*DeleteRootParams)(nil)},
		{SetRootArchived, &archive, archive, pin, (*SetRootArchivedParams)(nil)},
		{SetRootPinned, &pin, pin, archive, (*SetRootPinnedParams)(nil)},
		{ResolveRootRun, &resolve, resolve, remove, (*ResolveRootRunParams)(nil)},
	} {
		req := Request{InstanceID: testInstance, RequestID: "a", Method: tc.method, Params: tc.params}
		raw := mustEncode(t, req)
		if got := mustRead(t, bytes.NewReader(raw)).(Request); got.Method != tc.method || got.Params != tc.want ||
			!bytes.Contains(raw, []byte(`"base_head_seq":"9223372036854775807"`)) {
			t.Fatalf("changed %s parameters: %#v", tc.method, got)
		}
		for _, bad := range []any{tc.wrong, tc.missing, json.RawMessage(`{}`)} {
			req.Params = bad
			requireRejectedFrame(t, req, func(err error) bool { return err != nil })
		}
	}
	rename.Title, remove.Workspace = "\xff", "\xff"
	requireInvalidFrameUTF8(t, Request{testInstance, "a", RenameRoot, rename})
	requireInvalidFrameUTF8(t, Request{testInstance, "a", DeleteRoot, remove})
	if ValidSessionTitle(rename.Title) {
		t.Fatal("accepted an invalid UTF-8 title")
	}

	h := &sessionManageTestHost{}
	s := testServer(t, h, GroupCore)
	const target = `"workspace":"/目录","tree_id":"` + testTree + `"`
	const fields = target + `,"base_head_seq":"1"`
	for _, extra := range []string{`,"state":"failed","confirmed":false`, `,"state":"completed","confirmed":true`, `,"state":"cancelled"`} {
		if _, err := decodeSessionManageParams(ResolveRootRun, json.RawMessage(`{`+fields+extra+`}`)); err == nil {
			t.Fatalf("accepted invalid resolution %s", extra)
		}
	}
	for _, method := range []string{RenameRoot, DeleteRoot} {
		var suffix string
		bad := []string{"", "null", "[]", "{}"}
		if method == RenameRoot {
			suffix = `,"title":"标题"`
			bad = append(bad, `{`+fields+`}`, `{`+fields+suffix+`,"t\u0069tle":"other"}`)
			for _, title := range []string{`null`, `1`, `"\ud800"`, `"x\udc00"`, `""`, `" \u3000"`, `"x\t"`, `"x\n"`,
				`"\u0000x"`, `"x\u0085"`, `"x\u2028"`, `"x\u2029"`, `"` + strings.Repeat("中", 65) + `"`, `"` + strings.Repeat("🌟", 65) + `"`} {
				bad = append(bad, `{`+fields+`,"title":`+title+`}`)
			}
		} else {
			bad = append(bad, `{`+fields+`,"title":"extra"}`)
		}
		valid := `{` + fields + suffix + `}`
		bad = append(bad, `{`+target+suffix+`}`, `{`+fields+suffix+`,"extra":true}`, `{`+fields+suffix+`,"base_head_seq":"2"}`,
			strings.Replace(valid, "workspace", "Workspace", 1), strings.Replace(valid, "/目录", `\ud800`, 1),
			strings.Replace(valid, "/目录", "", 1), strings.Replace(valid, testTree, "short", 1),
			strings.Replace(valid, testTree, strings.ToUpper(testTree), 1))
		for _, seq := range []string{"1", "null", `""`, `"0"`, `"01"`, `"+1"`, `"-1"`, `" 1"`, `"9223372036854775808"`} {
			bad = append(bad, `{`+target+`,"base_head_seq":`+seq+suffix+`}`)
		}
		for _, params := range bad {
			raw := framedPayload(logsRequestPayload(testInstance, method, params))
			if got, err := ReadFrame(bytes.NewReader(raw)); err == nil || got != nil {
				t.Fatalf("accepted malformed %s: %q", method, params)
			}
			_, peer := inspectionClient(t, s, GroupCore)
			writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, params)))
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			writePeer(t, peer, raw)
			mustError(t, readPeer(t, peer), "", "protocol_error")
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("invalid parameters executed or registered a write")
	}
}

func TestSessionManagePendingWriteSurvivesDisconnect(t *testing.T) {
	rename := RenameRootParams{"/工作区", testTree, 7, " 同名🌟  "}
	remove := DeleteRootParams{"/工作区", testTree, 7}
	for _, tc := range []struct {
		method  string
		params  any
		changed []any
	}{
		{RenameRoot, rename, []any{
			RenameRootParams{"/other", testTree, 7, rename.Title}, RenameRootParams{rename.Workspace, otherTree, 7, rename.Title},
			RenameRootParams{rename.Workspace, testTree, 8, rename.Title}, RenameRootParams{rename.Workspace, testTree, 7, strings.TrimSpace(rename.Title)},
		}},
		{DeleteRoot, remove, []any{
			DeleteRootParams{"/other", testTree, 7}, DeleteRootParams{remove.Workspace, otherTree, 7}, DeleteRootParams{remove.Workspace, testTree, 8},
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			entered := make(chan context.Context, 1)
			release := make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			t.Cleanup(finish)
			h := &sessionManageTestHost{}
			h.write = func(ctx context.Context, p any) error {
				if h.calls.Load() != 1 || p != tc.params {
					return CommandError("head_conflict")
				}
				entered <- ctx
				<-release
				return ctx.Err()
			}
			s := testServer(t, h, GroupCore, GroupDiagnostics)
			peer, done := startPeer(t, s, nil)
			first, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
			if err != nil {
				t.Fatal(err)
			}
			// Reordered fields and an escaped surrogate pair must share the typed signature.
			fields := `"base_head_seq":"7","tree_id":"` + testTree + `","workspace":"/工作区"`
			if tc.method == RenameRoot {
				fields = `"title":" 同名\ud83c\udf1f  ",` + fields
			}
			writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, tc.method, "{"+fields+"}")))
			ctx := awaitValue(t, entered)
			_ = first.Close()
			awaitValue(t, done)
			if ctx.Err() != nil {
				t.Fatal("disconnect cancelled an accepted write")
			}

			retry, mixed := inspectionClient(t, s, GroupCore)
			sendConfigRaw(t, mixed, testInstance, LogsQuery, "null")
			mustError(t, readPeer(t, mixed), "a", "unsupported_command")
			sendClient(t, retry, "a", tc.method, tc.params)
			mustPing(t, retry)
			for _, changed := range tc.changed {
				sendClient(t, retry, "a", tc.method, changed)
				mustError(t, mustClientRead(t, retry), "a", "request_id_conflict")
			}
			if tc.method == RenameRoot {
				sendClient(t, retry, "a", DeleteRoot, remove)
			} else {
				sendClient(t, retry, "a", RenameRoot, rename)
			}
			mustError(t, mustClientRead(t, retry), "a", "request_id_conflict")
			sendClient(t, retry, "a", methodCancelRun, RunParams{testTree, otherTree})
			mustError(t, mustClientRead(t, retry), "a", "request_id_conflict")
			finish()
			want := Result{RequestID: "a", Value: Empty{}}
			if got := mustClientRead(t, retry); got != want {
				t.Fatalf("pending receipt = %#v", got)
			}
			again, _ := inspectionClient(t, s, GroupCore)
			sendClient(t, again, "a", tc.method, tc.params)
			if got := mustClientRead(t, again); got != want || h.calls.Load() != 1 || len(s.writes) != 0 {
				t.Fatalf("retained receipt = %#v, calls = %d", got, h.calls.Load())
			}
			if r := storedWrite(t, s, "a"); len(r.bytes) > 1024 || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil {
				t.Fatal("invalid retained success")
			}
		})
	}
}

func TestSessionManagePrivateReceipts(t *testing.T) {
	const private = "private-marker"
	rename := RenameRootParams{"/目录", testTree, 1, private}
	remove := DeleteRootParams{"/目录", testTree, 1}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{testRulesDetail{CommandError("run_busy"), private}, "run_busy"},
		{CommandError("run_unresolved"), "run_unresolved"},
		{CommandError("head_conflict"), "head_conflict"},
		{testRulesDetail{CommandError("delete_incomplete"), private}, "delete_incomplete"},
		{CommandError("not_found"), "not_found"},
		{fmt.Errorf("%w: %s", errInvalidWorkspace, private), "invalid_workspace"},
		{CommandError("storage_error"), "storage_error"},
		{CommandError("core_closing"), "core_closing"},
		{testRulesDetail{CommandError("invalid_title"), private}, "invalid_title"},
		{CommandError(private), "command_failed"},
		{errors.New(private), "command_failed"},
	} {
		h := &sessionManageTestHost{}
		h.write = func(context.Context, any) error {
			if h.calls.Load() == 1 {
				return tc.err
			}
			return nil
		}
		s := testServer(t, h, GroupCore)
		id := strings.Repeat("a", maxRequestID)
		want := hostError(id, tc.code)
		for _, caps := range [][]string{{GroupCore}, {GroupCore}} {
			c, peer := inspectionClient(t, s, caps...)
			if tc.code == "delete_incomplete" {
				sendClient(t, c, id, DeleteRoot, remove)
			} else {
				sendClient(t, c, id, RenameRoot, rename)
			}
			mustHostError(t, readPeer(t, peer), want.RequestID, want.Code)
		}
		r := storedWrite(t, s, id)
		if h.calls.Load() != 1 || len(r.bytes) > 1024 || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil {
			t.Fatal("duplicate execution or unsafe error retention")
		}
		if tc.code == "delete_incomplete" {
			c, _ := inspectionClient(t, s, GroupCore)
			sendClient(t, c, "fresh", DeleteRoot, remove)
			if got := mustClientRead(t, c); got != (Result{"fresh", Empty{}}) || h.calls.Load() != 2 {
				t.Fatal("a fresh cleanup request did not reach the host")
			}
		}
	}
}

func TestSessionManageClientFiltersOnlyPrivateReplies(t *testing.T) {
	caps := []string{GroupCore}
	peer, c, err := handshakeWithTestPeer(t, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: caps},
		mustEncode(t, HelloAck{Mode: ModePersistent, Major: ProtocolMajor, Minor: ProtocolMinor, InstanceID: testInstance, Capabilities: caps}))
	if err != nil {
		t.Fatal(err)
	}
	rename := RenameRootParams{"/目录", testTree, 1, "private-marker"}
	remove := DeleteRootParams{"/目录", testTree, 1}
	rules := Error{RequestID: "a", Code: "rules_error", Detail: "ordinary diagnostic"}
	for _, tc := range []struct {
		method string
		params any
		reply  Frame
		want   Error
	}{
		{RenameRoot, rename, Error{RequestID: "a", Code: "invalid_title", Detail: rename.Title}, Error{RequestID: "a", Code: "invalid_title"}},
		{DeleteRoot, remove, Error{RequestID: "a", Code: rename.Title, Detail: remove.Workspace}, Error{RequestID: "a", Code: "command_failed"}},
		{RenameRoot, rename, Result{"a", StatusResult{State: rename.Title}}, Error{RequestID: "a", Code: "protocol_error"}},
		{methodStartTurn, StartTurnParams{Workspace: "/work", Input: "hello"}, rules, rules},
	} {
		done := make(chan error, 1)
		go func() { done <- c.Send("a", tc.method, tc.params) }()
		readPeer(t, peer)
		if err := awaitValue(t, done); err != nil {
			t.Fatal(err)
		}
		go func() { done <- WriteFrame(peer, tc.reply) }()
		if got := mustClientRead(t, c); got != tc.want {
			t.Fatalf("unexpected reply to %s: %#v", tc.method, got)
		}
		if err := awaitValue(t, done); err != nil {
			t.Fatal(err)
		}
	}
}
