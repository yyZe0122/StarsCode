package localipc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestCheckpointScopesPermissionsAndPrivateGateFields(t *testing.T) {
	p := CheckpointParams{Workspace: "work", TreeID: strings.Repeat("1", 32), RunID: strings.Repeat("2", 32), HeadSeq: 7}
	decode := func(method string, p CheckpointParams, valid bool) {
		t.Helper()
		if err := checkCheckpointRequest(method, p); (err == nil) != valid {
			t.Fatalf("%s valid=%t: %v", method, valid, err)
		}
	}
	decode(TurnDiff, p, true)
	decode(RewindPreview, p, true)
	decode(RewindApply, p, false)
	p.Token = strings.Repeat("b", 64)
	for _, scope := range []string{"code", "conversation", "both", "all", ""} {
		p.Scope = scope
		decode(RewindApply, p, scope != "all" && scope != "")
		decode(RewindPreview, p, false)
	}
	p.Scope = "both"
	expect := checkpointExpected(RewindApply, p)
	reply := CheckpointResult{Checkpoint: CheckpointReply{Method: RewindApply, TreeID: p.TreeID, RunID: p.RunID, HeadSeq: 7, Scope: "code", Status: "applied"}}
	if expect.matches(reply) {
		t.Fatal("wrong scope accepted")
	}
	reply.Checkpoint.Scope = "both"
	if !expect.matches(reply) {
		t.Fatal("exact scope refused")
	}
	reply.Checkpoint.HeadSeq++
	if expect.matches(reply) {
		t.Fatal("wrong head accepted")
	}
	p = CheckpointParams{Workspace: p.Workspace, TreeID: p.TreeID, RunID: p.RunID, ApprovalID: "5", GateID: "review", Decision: driver.Deny, Feedback: "private feedback"}
	decode(WorkflowGateAnswer, p, true)
	decode(WorkflowGatePreview, p, false)
	if checkpointExpected(WorkflowGateAnswer, p).p.Feedback != "" {
		t.Fatal("expectation retained private feedback")
	}
	p.Decision = driver.Allow
	decode(WorkflowGateAnswer, p, false)
	p.Decision = driver.Deny
	p.Feedback = strings.Repeat("字", 2731)
	decode(WorkflowGateAnswer, p, false)
	p.Feedback = ""
	p.ApprovalID = "05"
	decode(WorkflowGateAnswer, p, false)
	p.ApprovalID, p.Decision = "5", ""
	p.Input = &workflow.Input{NodeID: "planet", AttemptNo: 1, OutputPort: "doc", InputPort: "doc", TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 3}
	decode(WorkflowGatePreview, p, true)
	raw, _ := json.Marshal(p)
	tampered := strings.Replace(string(raw), `"node_id"`, `"path":"private","node_id"`, 1)
	o, _ := parseObject([]byte(tampered))
	if _, err := decodeCheckpointParams(WorkflowGatePreview, o); err == nil {
		t.Fatal("client-supplied artifact path accepted")
	}
	for _, method := range []string{TurnDiff, RewindPreview, RewindApply, WorkflowGatePreview, WorkflowGateAnswer} {
		if (HelloAck{Major: ProtocolMajor, Mode: ModePersistent, Capabilities: []string{method}}).Allows(method) {
			t.Fatalf("%s missing prerequisite grants", method)
		}
		if !(HelloAck{Major: ProtocolMajor, Mode: ModePersistent, Capabilities: []string{Methods[method].Group}}).Allows(method) {
			t.Fatalf("%s refused exact grants", method)
		}
	}
}
