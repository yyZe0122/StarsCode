package core

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRuntimeFailureScopeAndPriority(t *testing.T) {
	id := session.NewID()
	first, _, _ := workflowTreeFixture(t, id)
	r, err := workflow.NewRuntime(id, *first.WorkflowGraph)
	if err != nil {
		t.Fatal(err)
	}
	r, err = r.Start(1, first.RunID, first.WorkflowAttempt.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	s := treeState{view: localipc.TreeView{TreeID: id}, workflow: r,
		calls: map[string]taskCall{id: {selection: driver.Selection{Driver: "codex"}}, "child": {selection: driver.Selection{Driver: "claude"}}}}
	if _, err := s.encodeWorkflowPage("missing", workflowPage{}, nil, workflowApprovals{}); err != driver.InvalidSelection {
		t.Fatalf("correctable cursor error changed: %v", err)
	}
	_, err = s.encodeWorkflowPage("", workflowPage{Supervision: strings.Repeat("PRIVATE", workflowPageBytes)}, nil, workflowApprovals{})
	adapter := driverAdapter{id: "codex", kind: officialDriver}
	f := terminalFailure(failed, adapter, err)
	if !errors.Is(err, errStorage) || f.Code != "turn_unknown" || f.RuntimeReason != "workflow_supervision" ||
		!s.validTurnFailure(id, f) || s.validTurnFailure("child", f) || terminalFailure(cancelled, adapter, err) != nil {
		t.Fatalf("wrong supervisor scope or outcome: %v, %+v", err, f)
	}
	raw, marshalErr := json.Marshal(f)
	if marshalErr != nil || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("private page escaped into failure")
	}
	s.workflow = nil
	if s.validTurnFailure(id, f) {
		t.Fatal("non-workflow root accepted a supervisor failure")
	}
	protocol := providerapi.OfficialFailure("codex", "protocol_invalid")
	protocol.RuntimeReason = "tool_identity"
	if terminalFailure(failed, adapter, errors.Join(err, providerapi.WithFailure(errors.New("PRIVATE"), protocol))) != protocol ||
		!s.validTurnFailure(id, protocol) || s.validTurnFailure("child", protocol) {
		t.Fatal("lost the original protocol evidence or accepted the wrong driver")
	}
	protocol.RuntimeReason, protocol.Check = "", "model_list"
	if s.validTurnFailure(id, protocol) {
		t.Fatal("accepted a discovery check in a turn")
	}
}
