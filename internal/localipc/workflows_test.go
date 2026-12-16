package localipc

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowTestHost struct {
	profileTestHost
	get WorkflowGetResult
}

func (h *workflowTestHost) WorkflowsList(context.Context, WorkflowsListParams) (WorkflowsListResult, error) {
	h.calls.Add(1)
	v := h.get
	return WorkflowsListResult{Workflows: []WorkflowSummary{{
		WorkflowID: v.Workflow.WorkflowID, DisplayName: v.Workflow.DisplayName, State: v.Workflow.State,
		Scope: v.Scope, Revision: v.Revision, Diagnostic: v.Diagnostic,
	}}}, nil
}

func (h *workflowTestHost) WorkflowGet(context.Context, WorkflowGetParams) (WorkflowGetResult, error) {
	h.calls.Add(1)
	return h.get, nil
}

func (h *workflowTestHost) WorkflowPreflight(_ context.Context, p WorkflowPreflightParams) (WorkflowPreflightResult, error) {
	h.calls.Add(1)
	return WorkflowPreflightResult{Ref: p.Ref, Basis: "running", Nodes: []WorkflowNodePreflight{
		{NodeID: "star", State: "allowed", Reason: "supported", Driver: "native"},
		{NodeID: "review", State: "blocked", Reason: "profile_conflict"},
		{NodeID: "gate", State: "conditional", Reason: "human_approval_required"},
	}}, nil
}

func (h *workflowTestHost) WorkflowSave(_ context.Context, p WorkflowSaveParams) (WorkflowWriteResult, error) {
	h.calls.Add(1)
	return WorkflowWriteResult{}, fmt.Errorf("private/path: %w", p.Workflow.Validate())
}

func (h *workflowTestHost) WorkflowArchive(_ context.Context, p WorkflowArchiveParams) (WorkflowWriteResult, error) {
	h.calls.Add(1)
	return WorkflowWriteResult{WorkflowWriteReceipt{p.Scope, p.WorkflowID, indexOther, workflow.Archived}}, nil
}

func (h *workflowTestHost) WorkflowDelete(_ context.Context, p WorkflowDeleteParams) (WorkflowWriteResult, error) {
	h.calls.Add(1)
	return WorkflowWriteResult{WorkflowWriteReceipt{p.Scope, p.WorkflowID, WorkflowAbsent, ""}}, nil
}

func TestWorkflowGatesBeforeParams(t *testing.T) {
	caps := []string{WorkflowsRead, WorkflowsManage, WorkflowsUse}
	cli := []string{"tree", TurnSelection, TurnRules, HumanInteractions, LatestRoot}
	tui := []string{"tree", RootView, LatestRoot, ListRoots, TurnSelection, HumanInteractions, TurnHandoff, RootHistory}
	all := slices.Concat(cli, tui, caps)
	for _, tc := range []struct {
		minor               uint32
		server, offer, want []string
	}{
		{6, all, slices.Concat(cli, caps), cli}, {7, all, tui, tui},
		{7, []string{WorkflowsRead, WorkflowsUse}, caps, []string{WorkflowsRead, WorkflowsUse}},
		{7, all, caps[1:2], caps[1:2]}, {7, all, caps[2:], caps[2:]},
	} {
		h := &workflowTestHost{}
		s := testServer(t, h, tc.server...)
		peer, _ := startPeer(t, s, nil)
		wire := &byteCountingConn{Conn: peer}
		c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
		if err != nil || !slices.Equal(c.Negotiated().Capabilities, sortedCapabilities(tc.want)) {
			t.Fatalf("capabilities: %v", err)
		}
		before := wire.written
		for _, method := range []string{WorkflowsList, WorkflowGet, WorkflowSave, WorkflowArchive, WorkflowDelete, WorkflowPreflight} {
			if slices.Contains(tc.want, workflowCapability(method)) {
				continue
			}
			if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
				t.Fatalf("missing client gate on %s", method)
			}
			sendConfigRaw(t, peer, otherTree, method, "null")
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			sendConfigRaw(t, peer, testInstance, method, `{"scope":0,"scope":1}`)
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
		if h.calls.Load() != 0 || len(s.writes) != 0 {
			t.Fatal("rejected request reached host or occupied a receipt")
		}
	}
}

const brokenWorkflow = `{"schema_version":1,"workflow_id":"demo","display_name":"Demo","state":"active","nodes":[{"node_id":"star","kind":"star"}],"edges":[],"terminal_ids":[],"limits":{"default_node_retries":0,"max_reworks_per_edge":2,"max_total_attempts":64}}`

func TestWorkflowStrictCodecAndDiagnostics(t *testing.T) {
	const save = `{"scope":"global","workflow_id":"demo","expected_revision":"absent","workflow":` + brokenWorkflow + `}`
	h := &workflowTestHost{}
	s := testServer(t, h, WorkflowsManage, TurnRules)
	for _, bad := range []string{
		strings.Replace(save, `"node_id"`, `"\u006eode_id":"star","node_id"`, 1),
		strings.Replace(save, `"kind"`, `"env":{},"kind"`, 1),
		strings.Replace(save, "Demo", strings.Repeat("x", workflow.MaxWorkflowBytes), 1),
		strings.Replace(save, "demo", "other", 1),
	} {
		_, peer := inspectionClient(t, s, WorkflowsManage)
		sendConfigRaw(t, peer, testInstance, WorkflowSave, bad)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("malformed declaration reached the host")
	}
	for _, caps := range [][]string{{WorkflowsManage}, {WorkflowsManage, TurnRules}} {
		_, peer := inspectionClient(t, s, caps...)
		sendConfigRaw(t, peer, testInstance, WorkflowSave, save)
		got := mustError(t, readPeer(t, peer), "a", "workflow_invalid")
		if got.Diagnostic == nil || got.Diagnostic.NodeID != "star" || got.Diagnostic.Field != "profile_ref" ||
			got.Detail != "" || strings.Contains(got.Error(), "private") || len(mustEncode(t, got)) > maxReceiptBytes {
			t.Fatal("missing or unsafe workflow diagnostic")
		}
		sendConfigRaw(t, peer, testInstance, WorkflowSave, strings.Replace(save, "Demo", "Edit", 1))
		mustError(t, readPeer(t, peer), "a", "request_id_conflict")
	}
	if h.calls.Load() != 1 {
		t.Fatal("re-executed rejected save")
	}
	location := workflow.ValidationError{EdgeID: "../path", Field: "edge_id", Reason: "duplicate edge"}
	if got, ok := workflowError(&location).(*workflow.ValidationError); !ok || *got != location {
		t.Fatal("lost exact edge ID in diagnostic")
	}
	for _, bad := range []*workflow.ValidationError{
		{EdgeID: "../path\n", Field: "edge_id", Reason: "duplicate edge"},
		{NodeID: "star", Field: "api_key", Reason: "profile_conflict"},
		{NodeID: "star", Field: "profile_ref", Reason: "private"},
	} {
		if workflowError(bad) != CommandError("workflow_invalid") {
			t.Fatal("unsafe diagnostic escaped")
		}
	}
}

func TestWorkflowReadsAndWithdrawal(t *testing.T) {
	w, err := workflow.Decode([]byte(brokenWorkflow))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := w.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	h := &workflowTestHost{get: WorkflowGetResult{Scope: ref.Scope, Revision: ref.Revision, Workflow: w, Diagnostic: w.Validate().(*workflow.ValidationError)}}
	s := testServer(t, h, WorkflowsRead, WorkflowsUse, WorkflowsManage)
	c, _ := inspectionClient(t, s, WorkflowsRead, WorkflowsUse)
	sendClient(t, c, "a", WorkflowsList, WorkflowsListParams{Scope: ref.Scope})
	if got := mustClientRead(t, c).(Result).Value.(WorkflowsListResult); got.Workflows[0].Diagnostic.NodeID != "star" {
		t.Fatal("lost list diagnostic")
	}
	sendClient(t, c, "a", WorkflowGet, WorkflowGetParams{Scope: ref.Scope, WorkflowID: ref.WorkflowID})
	if got := mustClientRead(t, c).(Result).Value.(WorkflowGetResult); got.Diagnostic.NodeID != "star" || got.Revision != ref.Revision {
		t.Fatal("lost editable declaration")
	}
	sendClient(t, c, "a", WorkflowPreflight, WorkflowPreflightParams{Workspace: "/w", Ref: ref})
	if got := mustClientRead(t, c).(Result).Value.(WorkflowPreflightResult); len(got.Nodes) != 3 || got.Ref != ref || len(s.writes) != 0 {
		t.Fatal("wrong preflight or read retained a receipt")
	}
	c, _ = inspectionClient(t, s, WorkflowsManage)
	target := WorkflowArchiveParams{Scope: ref.Scope, WorkflowID: ref.WorkflowID, ExpectedRevision: ref.Revision}
	sendClient(t, c, "a", WorkflowArchive, target)
	r := mustClientRead(t, c).(Result).Value.(WorkflowWriteResult).WorkflowWrite
	if r.State != workflow.Archived {
		t.Fatal("wrong archive state")
	}
	target.ExpectedRevision = r.Revision
	sendClient(t, c, "b", WorkflowDelete, WorkflowDeleteParams(target))
	if r := mustClientRead(t, c).(Result).Value.(WorkflowWriteResult).WorkflowWrite; r.Revision != WorkflowAbsent || r.State != "" {
		t.Fatal("wrong deletion receipt")
	}
}
