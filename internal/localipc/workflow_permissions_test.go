package localipc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestWorkflowPermissionInputs(t *testing.T) {
	p := workflowStartTarget()
	p.PermissionIntents = []WorkflowPermissionIntent{{NodeID: "star", Intent: WorkflowPreferReadOnly}}
	p.ShareTaskReports, p.ReviewSharing, p.AcceptedPermissionDigest = true, true, indexKey
	req := Request{testInstance, "a", WorkflowStart, p}
	if got := mustRead(t, bytes.NewReader(mustEncode(t, req))).(Request); !reflect.DeepEqual(got.Params, p) {
		t.Fatal("lost permission fields")
	}
	ref, _ := json.Marshal(p.Ref)
	base := `{"workspace":"/w","workflow_ref":` + string(ref)
	const good = `{"node_id":"star","intent":"prefer_read_only"}`
	for _, fields := range []string{
		`"permission_intents":null`, `"permission_intents":[null]`, `"permission_intents":[` + good + "," + good + "]",
		`"permission_intents":[{"node_id":"star","intent":"other"}]`,
		`"permission_intents":[{"node_id":"star","intent":"execute","permission":7}]`,
		`"permission_intents":[{"node_id":"star","intent":"execute","intent":"strict_read_only"}]`,
		`"share_task_reports":null`, `"share_task_reports":"true"`, `"accepted_permission_digest":"bad"`,
		`"review_sharing":null`, `"review_sharing":"false"`,
	} {
		if _, err := decodeWorkflowParams(WorkflowPreflight, []byte(base+","+fields+"}")); err == nil {
			t.Fatalf("accepted preflight %s", fields)
		}
		o, err := parseObject([]byte(base + `,"input":"go",` + fields + "}"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeWorkflowStartParams(o); err == nil {
			t.Fatalf("accepted start %s", fields)
		}
	}
}

func TestWorkflowPermissionResultRequiresExactScope(t *testing.T) {
	q := WorkflowPreflightParams{Ref: workflowStartTarget().Ref, ShareTaskReports: true, MainModel: "work/chat",
		PermissionIntents: []WorkflowPermissionIntent{{NodeID: "star", Intent: WorkflowPreferReadOnly}}}
	r := WorkflowPreflightResult{Ref: q.Ref, Basis: "running", Nodes: []WorkflowNodePreflight{
		{NodeID: "star", Driver: "codex", State: "allowed", Reason: "supported"},
		{NodeID: "review", Driver: "native", State: "conditional", Reason: "parent_call_required"},
		{NodeID: "gate", State: "conditional", Reason: "human_approval_required"},
	}, PermissionPlan: &WorkflowPermissionPlan{Digest: indexKey, ShareScope: strings.Repeat("c", 64), ShareTaskReports: true, RequiresConfirmation: true, Nodes: []WorkflowNodePermission{
		{NodeID: "star", Driver: "codex", Model: q.MainModel, Intent: WorkflowPreferReadOnly, Mode: "agent", ReadOnly: "instruction",
			Permissions: []string{"file_write", "mcp", "shell", "task"}, AddedPermissions: []string{"mcp"}},
		{NodeID: "review", Driver: "native", Model: "test/chat", Mode: "plan", ReadOnly: "enforced", Permissions: []string{}, AddedPermissions: []string{}},
	}}}
	raw, _ := json.Marshal(r)
	accepts := func(b []byte) bool {
		o, err := parseObject(b)
		if err != nil {
			return false
		}
		v, err := decodeWorkflowResult(o, len(b))
		return err == nil && q.reply().matches(v)
	}
	if !accepts(raw) {
		t.Fatal("valid permission plan rejected")
	}
	if accepts(bytes.ReplaceAll(raw, []byte(`"native"`), []byte(`"unknown"`))) {
		t.Fatal("unsupported workflow driver")
	}
	for from, to := range map[string]string{
		`"read_only":"instruction"`:    `"read_only":"enforced"`,
		`"model":"work/chat"`:          `"model":"other/chat"`,
		`"requires_confirmation":true`: `"requires_confirmation":false`,
		`"share_task_reports":true`:    `"share_task_reports":false`,
		`"share_scope":"`:              `"share_scope":"A`,
		`"share_scope":`:               `"unknown":`,
		`"intent":"prefer_read_only"`:  `"intent":"execute"`,
		`"added_permissions":["mcp"]`:  `"added_permissions":["task"]`,
		`"permissions":[]`:             `"permissions":["mcp"]`,
		`"read_only":"enforced"`:       `"private":1,"read_only":"enforced"`,
		indexKey:                       strings.Repeat("A", 64),
	} {
		bad := bytes.Replace(raw, []byte(from), []byte(to), 1)
		if bytes.Equal(raw, bad) || accepts(bad) {
			t.Errorf("accepted %s", to)
		}
	}
	r.PermissionPlan = nil
	if q.reply().matches(r) {
		t.Error("missing plan")
	}
}
