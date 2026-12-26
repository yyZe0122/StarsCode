package tui

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func chainFixture(t *testing.T, preset chainPreset, dir chainDirectory, id string) *chainBatch {
	t.Helper()
	b := &chainBatch{dir: dir, preset: preset}
	var refs []driver.ProfileRef
	for _, s := range preset.specs() {
		role := preset.profile(s, s.names[0])
		ref, err := role.Ref(driver.GlobalScope)
		if err != nil {
			t.Fatal(err)
		}
		b.roles = append(b.roles, chainRoleStep{profile: role, ref: ref})
		refs = append(refs, ref)
	}
	g := preset.graph(id, preset.name, refs)
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	b.graph = graphPhysical(t, g, driver.GlobalScope)
	return b
}

func TestStarChainDesktopPresets(t *testing.T) {
	read := func(file string) string {
		data, err := os.ReadFile("../../desktop/ui/src/workflow-" + file + ".ts")
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	source := read("presets")
	_, declarations, _ := strings.Cut(source, "export const workflowPresets = [")
	re := regexp.MustCompile(`(?s)workflow\(("[^"]+"),\s*t\(([^)]+)\),\s*t\(([^)]+)\),\s*(.*?)\),`)
	matches := re.FindAllStringSubmatch(declarations, -1)
	if len(matches) != 6 || len(chainPresets) != len(matches) {
		t.Fatal("desktop route count changed")
	}
	for id, name := range chainStages {
		if !strings.Contains(source, id+`: role("`+name+`")`) {
			t.Fatal("desktop role changed: " + id)
		}
	}
	for _, role := range []starProfilePreset{chainReader, chainDeveloper} {
		args := []any{role.kind, role.names[0], role.names[1], role.prompts, role.permissions}
		raw, _ := json.Marshal(args)
		compact := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if !strings.Contains(compact(source), "preset("+compact(string(raw[1:len(raw)-1]))+")") {
			t.Fatalf("role %s changed", role.names[0])
		}
	}
	for _, text := range chainSupervision {
		if !strings.Contains(source, strconv.Quote(text)) {
			t.Fatal("supervisor instruction drift")
		}
	}
	for _, part := range []string{`base.prompts[0] + "监督星链时，" + focus[0] + supervision[0]`, `[base.prompts[1], "In this workflow, " + focus[1], supervision[1]].join(" ")`, `permissions.size === 1 ? readOnly : role("交付协调")`, `key !== "task") ? "agent" : "plan"`, `port_id: id, type_id: id, modality: "text"`, `edge_id: "deliver_" + from`, `edge_id: from + "_to_" + to`, `on: "changes_requested"`} {
		if !strings.Contains(source, part) {
			t.Fatalf("desktop declaration changed: %s", part)
		}
	}
	if !strings.Contains(read("draft"), "default_node_retries: 2, max_reworks_per_edge: withRework ? 4 : 0, max_total_attempts: 128") ||
		!strings.Contains(read("edges"), "Math.min(2, graph.limits.max_reworks_per_edge || 2)") ||
		!strings.Contains(read("summary"), `const summary = "task_summary"`) || !strings.Contains(read("summary"), `nextWorkflowId("delegate", reserved)`) ||
		!strings.Contains(read("fields"), `return base + "-" + n`) {
		t.Fatal("desktop limits or summary wiring changed")
	}
	for i, m := range matches {
		p := chainPresets[i]
		var fields []json.RawMessage
		if err := json.Unmarshal([]byte("["+m[1]+",["+m[2]+"],["+m[3]+"],"+m[4]+"]"), &fields); err != nil {
			t.Fatal(err)
		}
		var want chainPreset
		var name, purpose [2]string
		dest := []any{&want.key, &name, &purpose, &want.focus, &want.path, &want.returns}
		for j, f := range fields {
			if err := json.Unmarshal(f, dest[j]); err != nil {
				t.Fatal(err)
			}
		}
		want.name, want.purpose = name[0], purpose[0]
		if !reflect.DeepEqual(want, p) {
			t.Fatalf("preset %d differs from desktop", i)
		}
		b := chainFixture(t, p, chainDirectory{}, p.name)
		g := b.graph.Workflow
		if len(p.match(b.graph)) != len(b.roles) || !slices.Equal(g.TerminalIDs, []string{p.path[len(p.path)-1]}) ||
			g.Limits.DefaultNodeRetries != 2 || g.Limits.MaxTotalAttempts != 128 || g.Limits.MaxReworksPerEdge != map[bool]int{true: 4}[len(p.returns) > 0] ||
			len(g.Edges) != 2*(len(b.roles)-1)+len(p.path)-1+len(p.returns) {
			t.Fatal("bad route or budget: " + p.key)
		}
		grants := driver.Task
		edges := map[string]workflow.Edge{}
		for _, e := range g.Edges {
			edges[e.EdgeID] = e
		}
		for j, stage := range p.path {
			node := g.Nodes[graphNodeIndex(g, stage)]
			if node.Required == nil || !*node.Required {
				t.Fatal("optional stage")
			}
			if stage == "approval" {
				if node.Kind != workflow.HumanGate || node.ProfileRef != nil || len(node.Outputs) != 0 {
					t.Fatal("gate with a role or output")
				}
			} else {
				grants |= b.roles[j+1].profile.Permissions()
				suffix := ""
				if j > 0 {
					suffix = "-" + strconv.Itoa(j+1)
				}
				a, d := edges["task_summary"+suffix], edges["delegate"+suffix]
				if a.From != "coordinator" || a.To != stage || a.InputPort != "task_summary" || a.OutputPort != "task_summary" ||
					d.From != "coordinator" || d.To != stage || d.Kind != workflow.Delegate || node.Outputs[0] != (workflow.Port{PortID: stage, TypeID: stage, Modality: "text"}) {
					t.Fatal("task or output drift: " + stage)
				}
			}
			if j > 0 {
				from := p.path[j-1]
				e := edges["deliver_"+from]
				if e.From != from || e.To != stage || e.InputPort != from || e.OutputPort != from {
					t.Fatal("missing delivery: " + stage)
				}
			}
		}
		if b.roles[0].profile.Permissions() != grants || (b.roles[0].profile.Mode == driver.Plan) != (grants == driver.Task) {
			t.Fatal("coordinator grants")
		}
		for _, r := range p.returns {
			e := edges[r[0]+"_to_"+r[1]]
			if e.From != r[0] || e.To != r[1] || e.On != "changes_requested" || e.MaxReworks != 2 {
				t.Fatal("rework drift")
			}
		}
	}
}

func TestStarChainExactMatch(t *testing.T) {
	p := chainPresets[3]
	b := chainFixture(t, p, chainDirectory{}, "自定义标识")
	g := cloneStarGraph(b.graph.Workflow)
	g.WorkflowPreset = ""
	slices.Reverse(g.Nodes)
	if p.match(graphPhysical(t, g, driver.GlobalScope)) == nil {
		t.Fatal("label or order was required")
	}
	for _, change := range []func(*workflow.WorkflowV1){
		func(v *workflow.WorkflowV1) { v.Limits.MaxTotalAttempts-- },
		func(v *workflow.WorkflowV1) { v.Nodes[0].Layout = &workflow.Layout{X: 12} },
		func(v *workflow.WorkflowV1) { v.Nodes[0].Model = "foo/bar" },
		func(v *workflow.WorkflowV1) { v.Edges[0].EdgeID = "custom" },
	} {
		copy := cloneStarGraph(b.graph.Workflow)
		change(&copy)
		if p.match(graphPhysical(t, copy, driver.GlobalScope)) != nil {
			t.Fatal("customized graph matched by label")
		}
	}
	s := p.specs()[1]
	role := b.roles[1].profile
	role.InitialPrompt = s.prompts[1]
	if !p.exact(s, role) {
		t.Fatal("English preset not recognized")
	}
	role.PermissionCeiling = []string{"shell"}
	if p.exact(s, role) {
		t.Fatal("extra grants auto-matched")
	}
	role.PermissionCeiling = []string{}
	role.InitialPrompt += "."
	if p.exact(s, role) {
		t.Fatal("changed instructions auto-matched")
	}
	role = b.roles[1].profile
	role.InputModalities = []string{agentprofile.Text, agentprofile.Image}
	if p.exact(s, role) {
		t.Fatal("extra modality auto-matched")
	}
	v := b.graph
	v.Scope = driver.WorkspaceScope
	v.Revision = localipc.WorkflowAbsent
	if p.match(v) != nil {
		t.Fatal("invalid revision")
	}
}
