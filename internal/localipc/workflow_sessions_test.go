package localipc

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowSessionsHostTest struct {
	fakeHost
	page WorkflowSessionsPage
}

func (h *workflowSessionsHostTest) ListWorkflowSessions(_ context.Context, p ListWorkflowSessionsParams) (WorkflowSessionsPage, error) {
	h.calls.Add(1)
	if p.Limit == 0 {
		return WorkflowSessionsPage{}, CommandError("invalid_result")
	}
	return h.page, nil
}

func TestWorkflowSessionsGatesAndWindow(t *testing.T) {
	row := WorkflowSessionSummary{
		Workspace: "/a", WorkspaceKey: indexKey, WorkspaceProject: WorkspaceProject{ProjectID: indexKey, ProjectRoot: "/a"},
		TreeID: testTree, HeadSeq: 1, UpdatedAt: testAt, Status: "waiting", Title: "会话", WorkflowName: "draft",
	}
	h := &workflowSessionsHostTest{page: WorkflowSessionsPage{WorkflowSessions: []WorkflowSessionSummary{row}}}
	s := testServer(t, h, GroupCore, GroupWorkflows, GroupDiagnostics)
	for _, grant := range []string{GroupCore, GroupWorkflows, GroupDiagnostics} {
		c, peer := inspectionClient(t, s, grant)
		if err := c.ListWorkflowSessions("a", ListWorkflowSessionsParams{}); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
			t.Fatalf("client with only %s sent request: %v", grant, err)
		}
		writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, ListWorkflowSessions, `{"view":"active","view":null}`)))
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
	}
	if h.calls.Load() != 0 {
		t.Fatal("missing grant reached host")
	}
	c, _ := inspectionClient(t, s, GroupWorkflows, GroupCore)
	for _, p := range []ListWorkflowSessionsParams{{View: "ended"}, {View: "archived"}, {View: "active", AfterID: testTree}} {
		sendClient(t, c, "a", ListWorkflowSessions, p)
		mustError(t, mustClientRead(t, c), "a", "invalid_result")
	}
	if err := c.ListWorkflowSessions("a", ListWorkflowSessionsParams{View: "active"}); err != nil {
		t.Fatal(err)
	}
	if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{"a", h.page}) || len(s.writes) != 0 {
		t.Fatalf("wrong read receipt: %#v", got)
	}
	ack := c.Negotiated()
	ack.Mode = ModeEphemeral
	if h.page.matchesConnection(ack) {
		t.Fatal("ephemeral result accepted project metadata")
	}
}

func TestWorkflowSessionsStrictFrames(t *testing.T) {
	for _, bad := range []string{
		`{}`, `{"view":"all"}`, `{"view":"active","limit":0}`, `{"view":"active","limit":51}`,
		`{"view":"active","view":"ended"}`, `{"view":"ended","workspace":"/a"}`, `{"view":"archived","after_id":""}`,
		`{"view":"active","after_id":null}`, `{"view":"ended","after_id":"` + strings.ToUpper(testTree) + `"}`,
	} {
		if _, err := decodeFrame(logsRequestPayload(testInstance, ListWorkflowSessions, bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	row := WorkflowSessionSummary{Workspace: "/a", WorkspaceKey: indexKey, TreeID: testTree, HeadSeq: math.MaxInt64,
		UpdatedAt: testAt, Title: "title", WorkflowName: "draft", Status: "terminated", ArchivedAt: testAt,
		WorkflowRef: &workflow.Ref{Scope: driver.GlobalScope, WorkflowID: "draft", Revision: indexOther}}
	good := Result{"a", WorkflowSessionsPage{WorkflowSessions: []WorkflowSessionSummary{row}, NextAfterID: testTree, Partial: true}}
	raw := mustEncode(t, good)
	if !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), good) {
		t.Fatal("lost workflow fields")
	}
	body := string(raw[frameHeaderSize:])
	for _, pair := range [][2]string{
		{`"terminated"`, `"waiting"`}, {`"terminated"`, `"failed"`}, {`"title":"title"`, `"title":"title","input":"private"`},
		{`"head_seq":"9223372036854775807"`, `"head_seq":"01"`}, {`"draft"`, `"a\nb"`}, {`"draft"`, `"` + strings.Repeat("界", 65) + `"`},
		{`"next_after_id":"` + testTree + `"`, `"next_after_id":"` + otherTree + `"`},
		{`"archived_at":`, `"pinned_at":"` + testAt + `","archived_at":`},
		{`"workflow_id":"draft"`, `"workflow_id":null`}, {`"partial":true`, `"partial":null`},
	} {
		if _, err := decodeFrame([]byte(strings.Replace(body, pair[0], pair[1], 1))); err == nil {
			t.Fatalf("accepted %s", pair[1])
		}
	}
	for _, status := range []string{"completed", "terminated", "unknown", "between_turns", "lost_run", "needs_decision", "waiting", "running"} {
		row.Status, row.ArchivedAt, row.PinnedAt = status, "", testAt
		mustEncode(t, Result{"a", WorkflowSessionsPage{WorkflowSessions: []WorkflowSessionSummary{row}}})
	}
	next := row
	next.TreeID = otherTree
	for _, rows := range [][]WorkflowSessionSummary{{row, row}, {next, row}, {row, {}}} {
		if _, err := EncodeFrame(Result{"a", WorkflowSessionsPage{WorkflowSessions: rows}}); err == nil {
			t.Fatal("accepted invalid workflow session ordering or row")
		}
	}
	page := WorkflowSessionsPage{WorkflowSessions: []WorkflowSessionSummary{row, next}}
	if (ListWorkflowSessionsParams{View: "active", Limit: 1}).indexReply().matches(page) {
		t.Fatal("accepted oversized page")
	}
	oversize := body + strings.Repeat(" ", MaxPayloadBytes-frameHeaderSize-len(body))
	if _, err := decodeFrame([]byte(oversize)); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("did not reserve longest request ID: %v", err)
	}
}
