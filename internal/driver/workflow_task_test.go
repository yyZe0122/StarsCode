package driver

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func TestWorkflowTaskActions(t *testing.T) {
	const seed = `[{"port_id":"draft","type_id":"doc","modality":"text","text":"\u6587"}, {"port_id":"code","type_id":"src","modality":"text","path":"main.go"}]`
	for _, tc := range []struct {
		raw  string
		want WorkflowAction
	}{
		{`{"action":"state"}`, WorkflowAction{Action: "state"}},
		{`{"action":"state","after_id":"node:draft"}`, WorkflowAction{Action: "state", AfterID: "node:draft"}},
		{`{"action":"seed","state_seq":"1","outputs":` + seed + `}`, WorkflowAction{Action: "seed", StateSeq: 1, Outputs: json.RawMessage(seed)}},
		{`{"node_id":"draft","action":"step","state_seq":"2"}`, WorkflowAction{Action: "step", StateSeq: 2, NodeID: "draft"}},
		{`{"action":"step","state_seq":"2","task_id":"old"}`, WorkflowAction{Action: "step", StateSeq: 2, TaskID: "old"}},
		{`{"action":"step","state_seq":"2","node_id":"draft","task_id":"old"}`, WorkflowAction{Action: "step", StateSeq: 2, NodeID: "draft", TaskID: "old"}},
		{`{"action":"rework","state_seq":"9007199254740993","edge_id":"redo","review_seq":"3"}`, WorkflowAction{Action: "rework", StateSeq: 9007199254740993, EdgeID: "redo", ReviewSeq: 3}},
		{`{"action":"complete","state_seq":"5"}`, WorkflowAction{Action: "complete", StateSeq: 5}},
	} {
		w, err := ParseHostedTask([]byte(tc.raw), true)
		if err != nil || !reflect.DeepEqual(w.Workflow, &tc.want) || w.Spec != (NodeSpec{}) || w.Prompt != "" || w.Run != nil {
			t.Errorf("wrong workflow dispatch for %s: %+v, %v", tc.raw, w, err)
		}
		if _, err := ParseHostedTask([]byte(tc.raw), false); err == nil {
			t.Errorf("ordinary task accepted %s", tc.raw)
		}
	}
}

func TestWorkflowTaskRejectsMixedOrAmbiguousInput(t *testing.T) {
	const out = `{"port_id":"draft","type_id":"doc","modality":"text","text":"data"`
	for _, raw := range []string{
		`{"prompt":"delegate"}`, `{"action":"admit"}`, `{"action":"state"}{}`, `{"Action":"state"}`,
		`{"action":"state","\u0061ction":"state"}`, `{"action":"state","state_seq":"1"}`, `{"action":"state","after_id":null}`,
		`{"action":"step","state_seq":"1"}`, `{"action":"step","node_id":"draft"}`, `{"action":"step","state_seq":"1","node_id":"draft","task_id":""}`,
		`{"action":"step","state_seq":"1","node_id":"draft","independent":true}`, `{"action":"seed","state_seq":"1","outputs":[]}`,
		`{"action":"step","state_seq":"1","node_id":"draft","notebook_approval_required":false}`,
		`{"action":"seed","state_seq":"1","outputs":[` + out + `,"model":"p/m"}]}`,
		`{"action":"seed","state_seq":"1","outputs":[` + out + `,"path":"x"}]}`,
		`{"action":"seed","state_seq":"1","outputs":[` + out + `,"\u0074ext":"other"}]}`,
		`{"action":"rework","state_seq":"2","edge_id":"redo","review_seq":1}`,
		`{"action":"rework","state_seq":"2","edge_id":"redo","review_seq":"0"}`,
		`{"action":"complete","state_seq":"1","node_id":"draft"}`,
	} {
		if got, err := ParseWorkflowAction([]byte(raw)); err != InvalidSelection || got != nil {
			t.Errorf("accepted %s: %+v, %v", raw, got, err)
		}
	}
	for _, seq := range []string{`0`, `1`, `"0"`, `"+1"`, `"-1"`, `"01"`, `"1e1"`, `"9223372036854775808"`} {
		if _, err := ParseWorkflowAction([]byte(`{"action":"complete","state_seq":` + seq + `}`)); err == nil {
			t.Errorf("accepted state_seq %s", seq)
		}
	}
	for _, name := range []string{"prompt", "kind", "model", "profile_ref", "worktree", "permission", "approval", "admission_seq", "budget", "run_id"} {
		if _, err := ParseWorkflowAction([]byte(`{"action":"step","state_seq":"1","node_id":"draft","` + name + `":"override"}`)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestWorkflowTaskSchema(t *testing.T) {
	var schema struct {
		Required             []string
		AdditionalProperties *bool
		Properties           map[string]struct {
			Type, Pattern        string
			MinLength, MaxLength int
			Enum                 []string
		}
	}
	if err := json.Unmarshal([]byte(WorkflowTaskSchema), &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if schema.AdditionalProperties == nil || *schema.AdditionalProperties || !slices.Equal(schema.Required, []string{"action"}) ||
		len(p) != 17 || p["model"].Type != "string" || !slices.Equal(p["action"].Enum, []string{"state", "seed", "step", "rework", "complete", "ask", "request_decision"}) ||
		p["brief"].MaxLength != MaxWorkflowBriefBytes || p["checks"].Type != "array" || p["attempt_no"].Type != "integer" ||
		p["question"].Type != "string" || p["issue"].Type != "string" || p["basis"].Type != "string" || p["scope"].Type != "string" ||
		p["outputs"].Type != "array" || p["state_seq"].Type != "string" || p["review_seq"].Type != "string" ||
		p["task_id"].Type != "string" || p["after_id"].Type != "string" {
		t.Fatal("workflow task schema disagrees with the supervisor grammar")
	}
	for _, key := range []string{"node_id", "edge_id", "port_id"} {
		id := p[key]
		if id.Type != "string" || id.Pattern != "" || id.MinLength != 1 || id.MaxLength != 64 {
			t.Fatalf("wrong workflow %s schema: %+v", key, id)
		}
	}
}

func TestSupervisionGrammar(t *testing.T) {
	const ref = `{"node_id":"review","attempt_no":2,"port_id":"report"}`
	const verified = `{"requirement_seq":"9007199254740993","verdict":"verified","basis":"Compared results","evidence_ref":` + ref + `}`
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		desc, _ := HostToolText(lang, "task", true)
		for _, line := range strings.Split(desc, "\n") {
			if !strings.HasPrefix(line, "{") {
				continue
			}
			w, err := ParseHostedTask([]byte(line), true)
			if err != nil || !w.Workflow.RequiresSupervision() {
				t.Fatalf("invalid supervision example %s", line)
			}
			for _, mode := range [][2]bool{{false, false}, {true, true}} {
				if _, err := ParseHostedTaskFor([]byte(line), mode[0], mode[1]); err == nil {
					t.Fatal("supervisor action available outside a new workflow")
				}
			}
		}
		desc, schema := HostToolTextFor(lang, "task", true, true)
		if strings.Contains(desc+schema, "request_decision") || strings.Contains(schema, "brief") || strings.Contains(schema, "checks") {
			t.Fatal("retained workflow advertised new actions")
		}
	}
	complete := func(checks string) []byte {
		return []byte(`{"action":"complete","state_seq":"12","checks":[` + checks + `]}`)
	}
	a, err := ParseWorkflowAction(complete(verified + `,{"requirement_seq":"1","verdict":"failed"}`))
	if err != nil || len(a.Checks) != 2 || a.Checks[0].RequirementSeq != 9007199254740993 ||
		*a.Checks[0].EvidenceRef != (WorkflowEvidenceRef{"review", 2, "report"}) || a.Checks[1].Verdict != "failed" {
		t.Fatal("lost evidence binding", a, err)
	}
	for _, checks := range []string{"", "null", verified + "," + verified,
		strings.Replace(verified, `"basis":`, `"basis":"one","basis":`, 1),
		strings.Replace(verified, `"attempt_no":2`, `"attempt_no":"2"`, 1),
		strings.Replace(verified, `"attempt_no":2`, `"attempt_no":2,"sha256":"PRIVATE"`, 1),
		strings.Replace(verified, ref, "null", 1), strings.Replace(verified, "Compared results", " ", 1),
		`{"requirement_seq":"1","verdict":"verified"}`, `{"requirement_seq":"01","verdict":"unverified"}`} {
		if _, err := ParseWorkflowAction(complete(checks)); err == nil {
			t.Errorf("accepted invalid checks %s", checks)
		}
	}
	for _, raw := range []string{
		`{"action":"step","node_id":"n","state_seq":"1","brief":"  "}`,
		`{"action":"step","node_id":"n","state_seq":"1","brief":"` + strings.Repeat("界", MaxWorkflowBriefBytes/3+1) + `"}`,
		`{"action":"ask","node_id":"n","state_seq":"1","attempt_no":0,"port_id":"p","question":"why?"}`,
		`{"action":"ask","node_id":"n","attempt_no":1,"port_id":"p","question":"why?"}`,
		`{"action":"request_decision","state_seq":"1","issue":"x","basis":"y","scope":"\u0000"}`,
		`{"action":"request_decision","state_seq":"1","issue":"x","basis":"y","scope":"files","model":"p/m"}`,
	} {
		if _, err := ParseWorkflowAction([]byte(raw)); err == nil {
			t.Error("invalid supervision arguments accepted")
		}
	}
}
