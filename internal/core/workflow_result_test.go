package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type resultWorkflow struct {
	workspace string
	c         *Core
	l         *testListener
	log       *session.SQLiteStore
	calls     <-chan driverCall
	root      driverCall
	page      workflowPage
	result    driver.TaskResult
}

func startResultWorkflow(t *testing.T, share bool, reviewer workflow.Kind) *resultWorkflow {
	t.Helper()
	config, dir := t.TempDir(), t.TempDir()
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "review thoroughly"))
	w := &save.Workflow
	doc := workflow.Port{PortID: "doc", TypeID: "draft", Modality: "text"}
	w.Nodes[2].Outputs = []workflow.Port{doc}
	w.Limits = workflow.Limits{DefaultNodeRetries: 1, MaxTotalAttempts: 12, MaxReworksPerEdge: 1}
	switch reviewer {
	case workflow.HumanGate:
		w.Edges = append(w.Edges, workflow.Edge{EdgeID: "redo", Kind: workflow.Rework, From: "gate", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1})
	case workflow.Planet:
		other := w.Nodes[2]
		other.NodeID = "side"
		second := doc
		second.PortID = "other"
		w.Nodes[0] = workflow.Node{NodeID: "review", Kind: workflow.Planet, ProfileRef: other.ProfileRef, Inputs: []workflow.Port{doc, second}}
		w.Nodes = append(w.Nodes, other)
		w.Edges = []workflow.Edge{
			w.Edges[0], {EdgeID: "delegate-side", Kind: workflow.Delegate, From: "star", To: "side"},
			{EdgeID: "delegate-review", Kind: workflow.Delegate, From: "star", To: "review"},
			{EdgeID: "read", Kind: workflow.Artifact, From: "planet", To: "review", OutputPort: "doc", InputPort: "doc"},
			{EdgeID: "read-side", Kind: workflow.Artifact, From: "side", To: "review", OutputPort: "doc", InputPort: "other"},
			{EdgeID: "redo", Kind: workflow.Rework, From: "review", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1},
			{EdgeID: "redo-side", Kind: workflow.Rework, From: "review", To: "side", On: workflow.ChangesRequested, MaxReworks: 1},
		}
		w.TerminalIDs = []string{"review"}
	default:
		w.Nodes[2].Outputs = append(w.Nodes[2].Outputs, workflow.Port{PortID: "file", TypeID: "draft", Modality: "text"})
		w.Nodes, w.Edges, w.TerminalIDs = w.Nodes[1:], w.Edges[:1], []string{"planet"}
		writeWorktreeFixture(t, filepath.Join(dir, "source.txt"), "PRIVATE path body")
	}
	return launchResultWorkflow(t, config, dir, share, save)
}

func launchResultWorkflow(t *testing.T, config, dir string, share bool, save localipc.WorkflowSaveParams) *resultWorkflow {
	t.Helper()
	return launchResultWorkflowWithStores(t, config, dir, share, save, memorySQLite(t), session.NewMemory())
}

func launchResultWorkflowWithStores(t *testing.T, config, dir string, share bool, save localipc.WorkflowSaveParams, log treeLog, store *session.Store) *resultWorkflow {
	t.Helper()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	c, l, calls := startTaskTreeCore(t, config, log, store)
	ref := savePermissionGraph(t, c, save)
	start := localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "go", PromptLanguage: "zh", ShareTaskReports: share}
	if share {
		start.AcceptedPermissionDigest = permissionReport(t, c, localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref, ShareTaskReports: true}).Digest
	}
	if _, err := c.WorkflowStart(start); err != nil {
		t.Fatal(err)
	}
	f := &resultWorkflow{workspace: dir, c: c, l: l, log: log.Database(), calls: calls}
	f.next(t)
	return f
}

func (f *resultWorkflow) next(t *testing.T) {
	t.Helper()
	select {
	case f.root = <-f.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("no supervisor call")
	}
	done := f.root.finish
	t.Cleanup(func() { close(done) })
	notebookDispatch(t, f.root)
	f.page = workflowPage{}
	if json.Unmarshal([]byte(f.root.request.Input), &f.page) != nil || !strings.Contains(f.page.Supervision, "验收") {
		t.Fatal("missing Chinese instructions")
	}
}

func (f *resultWorkflow) act(t *testing.T, a driver.WorkflowAction, reply string, reject bool) string {
	t.Helper()
	a.StateSeq = f.page.StateSeq
	work := driver.TaskWork{Workflow: &a}
	var prompt string
	if a.Action == "step" {
		work.RunWorkflow = func(ctx context.Context, n AdmittedNode, input string, create bool, opts driver.TurnOptions) (string, error) {
			if opts.Notebook != nil || opts.NotebookContext != nil {
				t.Error("planet inherited notebook")
			}
			receipt, err := opts.TaskStarted(opts.TaskRules.Summary())
			if err != nil {
				return "", err
			}
			if err = receipt(opts.TaskRules.SHA256()); err != nil {
				return "", err
			}
			prompt = input
			opts.Emit(driver.Event{Type: "delta", Text: "PRIVATE partial"})
			return reply, nil
		}
	}
	results, err := f.root.tasks.Dispatch(f.root.ctx, []driver.TaskWork{work})
	if err != nil || len(results) != 1 || (results[0].Err != nil) != reject {
		t.Fatalf("%s %s: %+v, %v", a.Action, a.NodeID, results, err)
	}
	f.result = results[0]
	raw := f.result.Text
	packed, _ := json.Marshal(map[string]string{"result": raw})
	f.page = workflowPage{}
	if len(packed) > driver.MaxTaskResultBytes || json.Unmarshal([]byte(raw), &f.page) != nil || strings.Contains(raw, "PRIVATE feedback") ||
		strings.Contains(raw, "PRIVATE raw") && (a.Action != "step" || reject || f.result.Recall == nil || len(f.page.Inline) == 0) || strings.Contains(raw, "PRIVATE path") {
		t.Fatalf("unexpected %s page (%d bytes)", a.Action, len(packed))
	}
	return prompt
}

func (f *resultWorkflow) artifact(t *testing.T, id, port string) driver.NotebookArgs {
	t.Helper()
	for _, o := range f.page.Artifacts {
		if o.NodeID == id && o.PortID == port && o.Valid {
			return driver.NotebookArgs{Action: "read_artifact", NodeID: id, PortID: port, AttemptNo: o.AttemptNo, SHA256: o.SHA256}
		}
	}
	t.Fatalf("missing artifact %s.%s", id, port)
	return driver.NotebookArgs{}
}

func (f *resultWorkflow) deny(t *testing.T, a driver.NotebookArgs) {
	t.Helper()
	if result, err := f.root.book.Call(f.root.ctx, a); err == nil || result.JSON != "" {
		t.Fatalf("allowed %+v", a)
	}
}

func (f *resultWorkflow) rebuilt(t *testing.T) string {
	t.Helper()
	raw, err := f.root.render(driver.WithNotebookInputs(f.root.ctx, nil, false), driver.MaxNotebookContextBytes)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *resultWorkflow) requireDelivery(t *testing.T, rebuilt string, ref driver.NotebookArgs, delivery string, offset int) {
	t.Helper()
	if !slices.ContainsFunc(f.page.Artifacts, func(a workflowPageArtifact) bool {
		return a.Valid && a.NodeID == ref.NodeID && a.AttemptNo == ref.AttemptNo && a.PortID == ref.PortID &&
			a.SHA256 == ref.SHA256 && a.Delivery == delivery && a.Offset == offset
	}) {
		t.Fatalf("expected %s #%d %s %s at %d, got %+v", ref.NodeID, ref.AttemptNo, ref.PortID, delivery, offset, f.page.Artifacts)
	}
	var summary notebookSummary
	if json.Unmarshal([]byte(rebuilt), &summary) != nil || summary.Workflow == nil {
		t.Fatal("missing rebuilt workflow")
	}
	w := summary.Workflow
	want := notebookPort{PortID: ref.PortID, SHA256: ref.SHA256, Delivery: delivery, Offset: offset}
	if w.StateSeq != f.page.StateSeq || w.NextAction != f.page.NextAction || w.CompleteRequested != f.page.CompleteRequested ||
		!slices.ContainsFunc(w.Nodes, func(n notebookNode) bool {
			return n.NodeID == ref.NodeID && n.OutputAttemptNo == ref.AttemptNo && slices.Contains(n.Outputs, want)
		}) {
		t.Fatalf("rebuilt workflow disagrees with %s #%d %+v: %+v", ref.NodeID, ref.AttemptNo, want, w)
	}
}

func (f *resultWorkflow) checkPublicAndReplay(t *testing.T) *treeState {
	t.Helper()
	id := f.root.tasks.Parent.TreeID
	cold := emptyTree(id)
	peer := versionedPeer(t, f.l, localipc.GroupCore)
	rows := readTree(t, f.log, id)
	if subscribeWire(t, peer, "workflow", id, 0).HeadSeq != int64(len(rows)) {
		t.Fatal("subscription gap")
	}
	for _, row := range rows {
		event := readWire(t, peer).(localipc.Event).Event
		if event.Seq != row.Seq || bytes.Contains(row.Payload, []byte("PRIVATE")) || bytes.Contains(event.Payload, []byte("PRIVATE")) ||
			row.Type == workflowSeeded && string(event.Payload) != "{}" ||
			bytes.Contains(event.Payload, []byte("workflow_result")) || bytes.Contains(event.Payload, []byte("review_feedback")) ||
			bytes.Contains(event.Payload, []byte("planet_failure")) || bytes.Contains(event.Payload, []byte("finding_failed")) {
			t.Fatalf("private data or sequence gap at %d", row.Seq)
		}
		record, err := decodeVersionedTreeRecord(row, cold.interactionVersion)
		if err != nil {
			t.Fatal(row.Type, err)
		}
		if span, ok := record.(workflowArtifactReadRecord); ok {
			if event.Type != contextChanged || string(event.Payload) != "{}" {
				t.Fatal("private artifact receipt reached subscriber")
			}
			launched := cold.strictAcceptance
			cold.strictAcceptance = nil
			if _, err := cold.project(row.Seq, span, f.c.history); err == nil {
				t.Fatal("accepted new receipt without supervised launch")
			}
			cold.strictAcceptance = launched
			for _, mutate := range []func(*workflowArtifactReadRecord){
				func(r *workflowArtifactReadRecord) { r.Offset++ }, func(r *workflowArtifactReadRecord) { r.End = -1 },
				func(r *workflowArtifactReadRecord) { r.ResultSeq-- }, func(r *workflowArtifactReadRecord) { r.AttemptNo++ },
				func(r *workflowArtifactReadRecord) { r.SHA256 = "" }, func(r *workflowArtifactReadRecord) { r.BindingSeq++ },
				func(r *workflowArtifactReadRecord) { r.CallSeq-- },
			} {
				bad := span
				mutate(&bad)
				if _, err := cold.project(row.Seq, bad, f.c.history); err == nil {
					t.Fatal("accepted a mismatched artifact receipt")
				}
			}
		}
		if out, ok := record.(outputRecord); ok && out.WorkflowResult != nil {
			missing := out
			missing.Review, missing.WorkflowResult = workflow.ChangesRequested, nil
			for _, writing := range []bool{false, true} {
				if _, _, err := cold.projectRow(row.Seq, missing, f.c.history, writing); err == nil {
					t.Fatal("unbound return admitted", writing)
				}
			}
			for _, change := range []func(*workflowResultRecord){
				func(r *workflowResultRecord) { r.NodeID = "star" }, func(r *workflowResultRecord) { r.AttemptNo++ },
				func(r *workflowResultRecord) { r.ReviewSeq++ }, func(r *workflowResultRecord) { r.Input.Ref.AdmissionSeq-- },
				func(r *workflowResultRecord) { r.Input.Ref.TreeID = session.NewID() },
			} {
				bad, body := out, *out.WorkflowResult
				in, ref := *body.Input, *body.Input.Ref
				bad.WorkflowResult, body.Input, in.Ref = &body, &in, &ref
				change(&body)
				if _, err := cold.project(row.Seq, bad, f.c.history); err == nil {
					t.Fatal("accepted mismatched private result")
				}
			}
		}
		view, err := cold.project(row.Seq, record, f.c.history)
		if err != nil {
			t.Fatal(row.Type, err)
		}
		cold.applyCommitted(view, record, f.c.history, row.At)
	}
	return cold
}

func TestWorkflowStepDeliveryBudget(t *testing.T) {
	// Use the same envelope and parser as the hosted tools, including
	// escaping the inner JSON a second time.
	for _, tc := range []struct {
		name, body     string
		tokens         *int64
		inline, report bool
	}{
		{"short", strings.Repeat("x", 4928), nil, true, true},
		{"within context", strings.Repeat("x", 3695), new(int64(1500)), true, true},
		{"narrow context", strings.Repeat("x", 3695), new(int64(350)), false, true},
		{"escaped", strings.Repeat("<", 4928), nil, false, true},
		{"full report fits", strings.Repeat("x", 8192), nil, true, true},
		{"context preview", strings.Repeat("x", 3695), new(int64(1800)), true, true},
		{"report does not fit", strings.Repeat("<", 3400), nil, true, false},
		{"preview does not fit", strings.Repeat("<", 3400), nil, true, false},
		{"no room", "private", new(int64(0)), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := workflowArtifactPage{NodeID: "planet", AttemptNo: 1, PortID: "doc", SHA256: strings.Repeat("a", 64), ResultSeq: 6, Text: tc.body}
			d := workflowStepDelivery{pages: []workflowArtifactPage{a}, tokens: tc.tokens,
				report: &workflowPageReport{NodeID: a.NodeID, AttemptNo: 1, ResultSeq: 6, Source: "planet", Text: "summary"}}
			switch tc.name {
			case "full report fits", "context preview":
				d.report.Text = strings.Repeat("x", 8192)
			case "report does not fit":
				d.report.Text = strings.Repeat("<", 1536)
			case "preview does not fit":
				d.report.Text = strings.Repeat("<", workflowReportBytes)
			}
			want := *d.report
			if tc.name == "context preview" {
				want.Text, want.Truncated = strings.Repeat("x", 1533)+"…", true
			}
			base, _ := json.Marshal(workflowPage{})
			raw := d.pack(workflowPage{}, base)
			wire, _ := json.Marshal(map[string]string{"result": raw})
			var page workflowPage
			if len(wire) > driver.MaxTaskResultBytes || json.Unmarshal([]byte(raw), &page) != nil ||
				(len(page.Inline) == 1) != tc.inline || len(d.included) != len(page.Inline) || (page.Report != nil) != tc.report ||
				tc.report && *page.Report != want ||
				tc.inline && page.Inline[0] != a || (len(page.ReadArtifact) == 1) != (!tc.inline && tc.report) {
				t.Fatalf("wire=%d inline=%d included=%d read=%d report=%t", len(wire), len(page.Inline), len(d.included), len(page.ReadArtifact), page.Report != nil)
			}
		})
	}
}

func TestWorkflowResultPrivateEcho(t *testing.T) {
	for _, brief := range []string{"", "PRIVATE supervisor brief"} {
		f := startResultWorkflow(t, true, "")
		echo := brief
		if echo == "" {
			echo = "PRIVATE path body"
		}
		reply := `{"outputs":[` + artifactDoc + `"text":"` + echo + `"},{"port_id":"file","type_id":"draft","modality":"text","path":"source.txt"}],"report":{"summary":"done","evidence":"` + echo + `"}}`
		prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet", Brief: brief}, reply, false)
		if !f.page.CanComplete || len(f.page.Inline) != 0 || len(f.page.ReadArtifact) != 0 || f.page.Report != nil || f.result.Recall != nil ||
			brief != "" && !strings.Contains(prompt, brief) {
			t.Fatal("private echo returned or invalidated the publication")
		}
		f.deny(t, f.artifact(t, "planet", "doc"))
		if packed, err := f.root.render(f.root.ctx, 8192); err != nil || strings.Contains(packed, echo) {
			t.Fatal("recovery exposed private input", err)
		}
	}
}

func TestWorkflowResultUpstreamPrivateEcho(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "review thoroughly"))
	w := &save.Workflow
	doc := workflow.Port{PortID: "doc", TypeID: "draft", Modality: "text"}
	seed := workflow.Port{PortID: "seed", TypeID: "draft", Modality: "text"}
	w.Nodes[1].Outputs, w.Nodes[2].Outputs = []workflow.Port{doc}, []workflow.Port{doc}
	w.Nodes[0] = workflow.Node{NodeID: "review", Kind: workflow.Planet, ProfileRef: w.Nodes[2].ProfileRef, Inputs: []workflow.Port{doc}}
	w.Nodes = append(w.Nodes, workflow.Node{NodeID: "relay", Kind: workflow.Planet, ProfileRef: w.Nodes[2].ProfileRef,
		Inputs: []workflow.Port{doc, seed}, Outputs: []workflow.Port{doc, seed}})
	w.Edges = []workflow.Edge{
		w.Edges[0], {EdgeID: "relay", Kind: workflow.Delegate, From: "star", To: "relay"},
		{EdgeID: "review", Kind: workflow.Delegate, From: "star", To: "review"},
		{EdgeID: "seed", Kind: workflow.Artifact, From: "star", To: "relay", OutputPort: "doc", InputPort: "seed"},
		{EdgeID: "copy", Kind: workflow.Artifact, From: "planet", To: "relay", OutputPort: "doc", InputPort: "doc"},
		{EdgeID: "read", Kind: workflow.Artifact, From: "relay", To: "review", OutputPort: "doc", InputPort: "doc"},
		{EdgeID: "redo", Kind: workflow.Rework, From: "review", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1},
	}
	w.TerminalIDs, w.Limits.MaxReworksPerEdge = []string{"review"}, 1
	writeWorktreeFixture(t, filepath.Join(dir, "source.txt"), "PRIVATE source")
	writeWorktreeFixture(t, filepath.Join(dir, "seed.txt"), "PRIVATE seed")
	f := launchResultWorkflow(t, config, dir, true, save)
	f.act(t, driver.WorkflowAction{Action: "seed", Outputs: json.RawMessage(`[` + artifactDoc + `"path":"seed.txt"}]`)}, "", false)
	step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
	relay := driver.WorkflowAction{Action: "step", NodeID: "relay"}
	const reply = `{"outputs":[` + artifactDoc + `"text":"quoted PRIVATE source"},{"port_id":"seed","type_id":"draft","modality":"text","text":"PRIVATE seed"}],"report":{"summary":"done","evidence":"saw PRIVATE source"}}`
	f.act(t, step, `{"outputs":[`+artifactDoc+`"path":"source.txt"}]}`, false)
	first := f.artifact(t, "planet", "doc")
	if prompt := f.act(t, relay, reply, false); !strings.Contains(prompt, "PRIVATE source") || !strings.Contains(prompt, "PRIVATE seed") {
		t.Fatal("missing admitted file inputs")
	}
	if f.page.Report != nil || len(f.page.Inline) != 0 || len(f.page.ReadArtifact) != 0 || f.result.Recall != nil {
		t.Fatalf("upstream file echo reached supervisor: report=%t inline=%d", f.page.Report != nil, len(f.page.Inline))
	}
	f.deny(t, f.artifact(t, "relay", "doc"))
	f.deny(t, f.artifact(t, "relay", "seed"))
	prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"},
		`{"outputs":[],"review":"changes_requested","review_feedback":"revise","report":{"gaps":"check quoted PRIVATE source"}}`, false)
	if !strings.Contains(prompt, "quoted PRIVATE source") || f.page.Report != nil || len(f.page.Reworks) != 1 {
		t.Fatal("lost formal delivery or exposed the forwarded text")
	}
	cold := f.checkPublicAndReplay(t)
	if len(cold.workflowResults) != 1 || cold.workflowResults[cold.workflow.ResultSeq("review")].nodeID != "review" {
		t.Fatal("unexpected private result besides review feedback")
	}
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: f.page.Reworks[0].ReviewSeq}, "", false)
	f.act(t, step, "PRIVATE source", false)
	if next := f.artifact(t, "planet", "doc"); next.SHA256 != first.SHA256 || next.AttemptNo == first.AttemptNo {
		t.Fatal("expected the same bytes from a new attempt")
	}
	f.act(t, relay, reply, false)
	if f.page.Report == nil || f.page.Report.Evidence != "saw PRIVATE source" || len(f.page.Inline) != 1 ||
		f.page.Inline[0].PortID != "doc" || f.page.Inline[0].Text != "quoted PRIVATE source" {
		t.Fatal("authorized inline copy withheld or seed disclosed")
	}
}

func TestWorkflowResultRetainedGrant(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.Planet)
	tree := f.c.tree(f.root.tasks.Parent.TreeID)
	defer f.c.releaseTree(tree)
	tree.mu.Lock()
	tree.state.strictAcceptance = nil // exercise dispatch with a retained launch
	tree.mu.Unlock()
	const reply = `{"outputs":[` + artifactDoc + `"text":"PRIVATE raw"}],"report":"summary"}`
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, reply, false)
	if f.page.Report == nil || f.page.Report.Text != "summary" || len(f.page.Inline) != 0 || f.result.Recall != nil {
		t.Fatal("changed the retained step's disclosure")
	}
	page, err := f.root.book.Call(f.root.ctx, f.artifact(t, "planet", "doc"))
	if err != nil || !strings.Contains(page.JSON, "PRIVATE raw") || page.Received != nil {
		t.Fatal("changed the retained manual read", err)
	}
	long := strings.Repeat("中", 600)
	prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, strings.Replace(reply, "summary", long, 1), false)
	if !strings.Contains(prompt, "1536 个 UTF-8 字节") || f.page.Report == nil || f.page.Report.Text != handoffExcerpt(long, 1536, "…") ||
		len(f.page.Inline) != 0 || f.result.Recall != nil {
		t.Fatal("retained launch acquired a larger report or automatic delivery")
	}
}

func TestWorkflowResultReportLimit(t *testing.T) {
	f := startResultWorkflow(t, true, "")
	const summary, evidence = "已交付", "核对了标题"
	gaps := strings.Repeat("<", 4000) + strings.Repeat("缺", 1600)
	reply := `{"outputs":[` + artifactDoc + `"text":"PRIVATE raw"},{"port_id":"file","type_id":"draft","modality":"text","path":"source.txt"}],"report":{"summary":"` + summary + `","evidence":"` + evidence + `","gaps":"` + gaps + `"}}`
	prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, reply, false)
	preview := f.page.Report
	if !strings.Contains(prompt, "8192 个 UTF-8 字节") || preview == nil || !preview.Truncated || preview.Gaps != handoffExcerpt(gaps, 1536/3, "…") ||
		len(f.page.Inline) != 1 || f.page.Inline[0].Text != "PRIVATE raw" || f.result.Recall == nil || f.result.Recall.Received() != nil {
		t.Fatal("report displaced the inline delivery or lost the marked preview")
	}
	full, err := f.c.notebookReader(t.Context(), f.checkPublicAndReplay(t)).planetReport("planet")
	if err != nil || full == nil || full.Text != summary || full.Evidence != evidence ||
		full.Gaps != handoffExcerpt(gaps, 8192-len(summary)-len(evidence), "…") || !utf8.ValidString(full.Gaps) || full.preview() != *preview {
		t.Fatal("incorrect shared UTF-8 report budget or preview", err)
	}
	for _, basis := range []string{summary, evidence, preview.Gaps, strings.TrimSuffix(preview.Gaps, "…")} {
		check := driver.WorkflowCheck{RequirementSeq: 1, Verdict: "verified", Basis: basis,
			EvidenceRef: &driver.WorkflowEvidenceRef{NodeID: "planet", AttemptNo: 1, PortID: "doc"}}
		f.act(t, driver.WorkflowAction{Action: "complete", Checks: []driver.WorkflowCheck{check}}, "", true)
		if f.page.Acceptance != nil || !f.page.CanComplete {
			t.Fatal("repeated report changed acceptance")
		}
	}
}

func TestWorkflowResultReportAndPrivateArtifact(t *testing.T) {
	for _, share := range []bool{false, true} {
		t.Run(map[bool]string{true: "authorized", false: "no-grant"}[share], func(t *testing.T) {
			f := startResultWorkflow(t, share, "")
			if strings.Contains(f.page.Supervision, "read_artifact") != share {
				t.Fatal("wrong grant instructions")
			}
			const tail = "newly-configured-test-value"
			text := "中PRIVATE raw" + strings.Repeat("中文<>&\n\\\"", 900) + tail
			report := "PRIVATE 独立审查未通过" + strings.Repeat("<", workflowReportBytes)
			msg, _ := json.Marshal(text)
			short, _ := json.Marshal(report)
			reply := `{"outputs":[` + artifactDoc + `"text":` + string(msg) + `},{"port_id":"file","type_id":"draft","modality":"text","path":"source.txt"}],"review":"changes_requested","report":` + string(short) + `,"review_feedback":"PRIVATE feedback"}`
			prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, reply, false)
			if !strings.Contains(prompt, "独立审查") || !f.page.CanComplete || len(f.page.Reworks) != 0 || f.page.Blocked != nil {
				t.Fatal("standalone review blocked")
			}
			doc := f.artifact(t, "planet", "doc")
			file := f.artifact(t, "planet", "file")
			f.deny(t, file)
			rebuilt := f.rebuilt(t)
			f.requireDelivery(t, rebuilt, file, "reference_only", 0)
			f.requireDelivery(t, rebuilt, doc, map[bool]string{true: "readable", false: "reference_only"}[share], 0)
			got := f.page.Report
			if len(f.page.Inline) != 0 || f.result.Recall != nil || (len(f.page.ReadArtifact) == 1) != share {
				t.Fatal("long or file output included, or wrong read fallback")
			}
			if !share {
				if got != nil {
					t.Fatal("ungranted report")
				}
				f.deny(t, doc)
				if cold := f.checkPublicAndReplay(t); len(cold.workflowResults) != 0 || !cold.workflowFindingFailed("planet") {
					t.Fatal("ungranted private data or missing explicit failure")
				}
				return
			}
			raw, _ := json.Marshal(f.page.ReadArtifact[0])
			if a, err := driver.ParseNotebookArgs(raw, true); err != nil || a != doc {
				t.Fatal("unusable read fallback", err)
			}
			if got == nil || got.NodeID != "planet" || got.AttemptNo != 1 || !strings.HasPrefix(got.Text, "PRIVATE 独立审查未通过") || len(got.Text) > workflowReportBytes {
				t.Fatalf("invalid report %+v", got)
			}
			if !got.Truncated || got.Text != handoffExcerpt(report, 1536, "…") {
				t.Fatal("escaped report lost the original short preview")
			}
			f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
			if f.page.Report != nil {
				t.Fatal("report leaked to state")
			}
			p, progress := notebookReadPage(t, f.root, "progress", 0)
			if !strings.Contains(progress.JSON, "独立审查未通过") || strings.Contains(progress.JSON, "PRIVATE feedback") {
				t.Fatal("report absent or contaminated")
			}
			var recorded strings.Builder
			for {
				for _, item := range p.Items {
					if item.Kind == "report" && item.Seq == got.ResultSeq {
						recorded.WriteString(item.Text)
					}
				}
				if p.NextOffset == 0 {
					break
				}
				p, _ = notebookReadPage(t, f.root, "progress", p.NextOffset)
			}
			wantReport := handoffExcerpt(report, 8192, "…")
			if recorded.String() != "planet #1\n"+wantReport {
				t.Fatal("paged notebook did not retain the longer report")
			}
			for _, change := range []func(*driver.NotebookArgs){
				func(a *driver.NotebookArgs) { a.Offset = 1 }, func(a *driver.NotebookArgs) { a.Offset = len(text) + 1 },
				func(a *driver.NotebookArgs) { a.PortID = "unknown" }, func(a *driver.NotebookArgs) { a.AttemptNo++ },
				func(a *driver.NotebookArgs) { a.NodeID = "star" }, func(a *driver.NotebookArgs) { a.SHA256 = strings.Repeat("0", 64) },
			} {
				bad := doc
				change(&bad)
				f.deny(t, bad)
			}
			skip := doc
			skip.Offset = len(text) - len(tail)
			last, err := f.root.book.Call(f.root.ctx, skip)
			if err != nil || last.Received == nil || last.Received() != nil {
				t.Fatal("could not read out of order", err)
			}
			if cold := f.checkPublicAndReplay(t); len(cold.notebook.artifacts) != 0 || !cold.workflowFindingFailed("planet") {
				t.Fatal("summary or skipped page established receipt, or standalone finding lost")
			}
			f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
			f.requireDelivery(t, f.rebuilt(t), doc, "readable", 0)
			var all strings.Builder
			for a := doc; ; {
				part, err := f.root.book.Call(f.root.ctx, a)
				var page workflowArtifactPage
				if err != nil || len(part.JSON) > driver.MaxNotebookResultBytes || json.Unmarshal([]byte(part.JSON), &page) != nil || page.Offset != all.Len() || page.SHA256 != a.SHA256 || !utf8.ValidString(page.Text) || page.Text == "" {
					t.Fatal("invalid artifact page", err)
				}
				if part.Received == nil || part.Received() != nil {
					t.Fatal("receipt failed")
				}
				if page.Offset == 0 {
					cold := f.checkPublicAndReplay(t)
					if cold.workflowArtifactDelivered(doc.NodeID, doc.AttemptNo, doc.PortID, doc.SHA256) ||
						cold.notebook.artifacts[workflowArtifactKey{page.ResultSeq, doc.PortID}] != len(page.Text) {
						t.Fatal("partial receipt was not bound to its exact prefix")
					}
				}
				all.WriteString(page.Text)
				if page.NextOffset == 0 {
					break
				}
				if page.NextOffset != all.Len() {
					t.Fatal("bad byte cursor")
				}
				f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
				f.requireDelivery(t, f.rebuilt(t), doc, "partial", all.Len())
				a.Offset = page.NextOffset
			}
			if all.String() != text {
				t.Fatal("paged artifact mismatch")
			}
			f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
			f.requireDelivery(t, f.rebuilt(t), doc, "delivered", 0)
			cold := f.checkPublicAndReplay(t)
			delivered := func() bool { return cold.workflowArtifactDelivered(doc.NodeID, doc.AttemptNo, doc.PortID, doc.SHA256) }
			if !delivered() || !cold.workflowFindingFailed("planet") || cold.workflow.StateSeq != f.page.StateSeq {
				t.Fatal("lost receipt, independent finding or workflow state on replay")
			}
			q := f.c.notebookReader(t.Context(), cold)
			if r, err := q.planetReport("planet"); err != nil || r == nil || r.Text != wantReport || r.Truncated || r.preview() != *got {
				t.Fatal("cold report", err)
			}
			bad := f.root.tasks.Parent
			bad.TreeID = session.NewID()
			bad.TaskID = bad.TreeID
			if _, err := q.readArtifact(bad, doc); err == nil {
				t.Fatal("cross-tree read")
			}
			frozen := cold.selection
			cold.selection.BackendRef += "changed"
			if _, err := q.readArtifact(f.root.tasks.Parent, doc); err == nil || delivered() {
				t.Fatal("changed recipient")
			}
			cold.selection = frozen
			cold.selection.Permission &^= driver.Task
			if _, err := q.readArtifact(f.root.tasks.Parent, doc); err == nil || delivered() {
				t.Fatal("lost task permission")
			}
			cold.selection = frozen
			cold.shared.withdrawnBackends = map[backendIdentity]bool{identityOf(frozen): true}
			if delivered() {
				t.Fatal("withdrawn recipient retained evidence")
			}
			cold.shared.withdrawnBackends = nil
			cold.workflowGrants = nil
			if _, err := q.readArtifact(f.root.tasks.Parent, doc); err == nil {
				t.Fatal("legacy graph acquired new grant")
			}
			f.c.configMu.Lock()
			f.c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(tail))
			f.c.invalidateQuotasLocked()
			f.c.configMu.Unlock()
			f.deny(t, doc)
			f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
			f.requireDelivery(t, f.rebuilt(t), doc, "reference_only", 0)
			if _, page := notebookReadPage(t, f.root, "progress", 0); strings.Contains(page.JSON, "独立审查未通过") {
				t.Fatal("report survived reclassification of its full publication")
			}
		})
	}
}

func TestWorkflowResultModelReworkAndRestoration(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.Planet)
	const draft = `{"outputs":[` + artifactDoc + `"text":"PRIVATE raw"}],"review":"changes_requested","report":{"summary":"PRIVATE old","evidence":"observed","gaps":"not tested"}}`
	step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
	review := driver.WorkflowAction{Action: "step", NodeID: "review"}
	f.act(t, step, draft, false)
	old := f.artifact(t, "planet", "doc")
	first := f.result.Recall
	if first == nil || f.page.Report == nil || f.page.Report.Source != "planet" || f.page.Report.Evidence != "observed" ||
		f.page.Report.Gaps != "not tested" || f.page.Report.ResultSeq != f.page.Inline[0].ResultSeq {
		t.Fatal("missing structured delivery")
	}
	echo := first.Receipt(t.Context(), time.Now().Add(time.Minute), func() error { return nil })
	if echo(first.JSON+" ") != nil || len(f.checkPublicAndReplay(t).notebook.artifacts) != 0 || echo(first.JSON) != nil {
		t.Fatal("inexact receipt or lost matching echo")
	}
	late, err := f.root.book.Call(f.root.ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, `{"outputs":[`+artifactDoc+`"text":"PRIVATE raw"}],"report":"PRIVATE side"}`, false)
	side := f.artifact(t, "side", "doc")
	if f.result.Recall.Received() != nil {
		t.Fatal("lost second short delivery")
	}
	delivered := func(s *treeState, a driver.NotebookArgs) bool {
		return s.workflowArtifactDelivered(a.NodeID, a.AttemptNo, a.PortID, a.SHA256)
	}
	if s := f.checkPublicAndReplay(t); !s.workflowFindingFailed("planet") || !delivered(s, old) || !delivered(s, side) {
		t.Fatal("missing current findings or receipts")
	}
	const decision = `{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE feedback","report":"PRIVATE verdict"}`
	f.act(t, review, "example "+decision, true)
	prompt := f.act(t, review, decision, false)
	if !strings.Contains(prompt, "review_targets") || f.page.Report == nil || f.page.Report.Text != "PRIVATE verdict" || len(f.page.Reworks) != 2 {
		t.Fatal("missing dual return or separate report")
	}
	seq := f.page.Reworks[0].ReviewSeq
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: seq - 1}, "", true)
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: seq}, "", false)
	f.deny(t, old)
	if late.Received() != nil {
		t.Fatal("retired receipt interrupted rework")
	}
	cold := f.checkPublicAndReplay(t)
	if cold.workflowFindingFailed("planet") || delivered(cold, old) || cold.workflowFindingFailed("side") || !delivered(cold, side) {
		t.Fatal("rework did not retire only affected evidence")
	}
	feedback, source, err := f.c.modelReview(t.Context(), cold, "planet")
	if err != nil || feedback != "PRIVATE feedback" || source == nil || source.NodeID != "review" || source.AttemptNo != 2 || source.ReviewSeq != seq || len(source.Reviewed) != 1 || source.Reviewed[0].NodeID != "planet" || source.Reviewed[0].SHA256 != old.SHA256 || source.Reviewed[0].AttemptNo != old.AttemptNo || cold.workflow.NextFeedbackSeq("planet") != 0 || cold.workflow.NextModelFeedbackSeq("side") != 0 {
		t.Fatalf("wrong pinned machine feedback %+v: %v", source, err)
	}
	prev := f.root
	prev.finish <- nil
	f.next(t)
	if _, err := prev.book.Call(prev.ctx, f.artifact(t, "side", "doc")); err == nil {
		t.Fatal("old root read")
	}
	packed, err := f.root.render(f.root.ctx, 8192)
	if err != nil || !strings.Contains(packed, "PRIVATE side") || strings.Contains(packed, "PRIVATE old") || strings.Contains(packed, "PRIVATE verdict") || strings.Contains(packed, "PRIVATE feedback") {
		t.Fatalf("bad restored notebook %q, %v", packed, err)
	}
	prompt = f.act(t, step, `{"outputs":[]}`, true)
	if detail := f.checkPublicAndReplay(t).planetFailureFor("planet"); detail == nil || detail.Reason != "workflow_output_invalid" || detail.CheckToolEffects {
		t.Fatalf("invalid port delivery lost its cause: %+v", detail)
	}
	if !strings.Contains(prompt, `"review_feedback":"PRIVATE feedback"`) || !strings.Contains(prompt, `"review_source":`) || !strings.Contains(prompt, old.SHA256) || strings.Contains(prompt, "rework_feedback") || strings.Contains(prompt, "PRIVATE verdict") {
		t.Fatal("wrong rework delivery")
	}
	prompt = f.act(t, step, "PRIVATE raw", false)
	if strings.Contains(prompt, "PRIVATE feedback") || strings.Contains(prompt, "review_source") || f.page.Report != nil {
		t.Fatal("repeated feedback or implicit report")
	}
	current := f.artifact(t, "planet", "doc")
	if s := f.checkPublicAndReplay(t); delivered(s, current) || s.workflowFindingFailed("planet") || !delivered(s, side) {
		t.Fatal("identical hash inherited an old receipt or failure, or side branch lost its receipt")
	}
	if current.AttemptNo != 3 || current.SHA256 != old.SHA256 {
		t.Fatal("same-digest fixture changed")
	}
	f.deny(t, old)
	if _, err := f.root.book.Call(f.root.ctx, current); err != nil {
		t.Fatal("new version denied", err)
	}
	f.act(t, review, `{"outputs":[],"review":"approved","report":"PRIVATE accepted"}`, false)
	f.act(t, driver.WorkflowAction{Action: "complete"}, "", false)
	cold = f.checkPublicAndReplay(t)
	if cold.workflow.NextModelFeedbackSeq("planet") != 0 || cold.planetFailureFor("planet") != nil {
		t.Fatal("cold replay redelivered feedback or a superseded failure")
	}
}

func TestWorkflowResultFeedbackEcho(t *testing.T) {
	const feedback = "PRIVATE feedback 修改结果\n核实证据"
	const clean = "已修改并核实，测试待运行"
	for _, tc := range []struct {
		name     string
		reviewer workflow.Kind
		report   string
	}{
		{"model quote", workflow.Planet, "已处理：" + feedback + "。"},
		{"human quote across excerpt boundary", workflow.HumanGate, strings.Repeat("a", workflowReportBytes-8) + feedback},
		{"independent report", workflow.Planet, clean},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startResultWorkflow(t, true, tc.reviewer)
			step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
			f.act(t, step, "draft", false)
			encoded, _ := json.Marshal(feedback)
			key := "review_feedback"
			if tc.reviewer == workflow.Planet {
				f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, "other", false)
				decision := `{"outputs":[],"review":"changes_requested","review_feedback":` + string(encoded) + `,"report":` + string(encoded) + `}`
				f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"}, decision, false)
			} else {
				key = "rework_feedback"
				root := f.root.tasks.Parent
				run := localipc.StartTurnResult{TreeID: root.TreeID, RunID: root.RunID}
				gate := driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: f.page.StateSeq}
				done := make(chan []driver.TaskResult, 1)
				go func() { done <- dispatchTaskResults(f.root.tasks, f.root.ctx, []driver.TaskWork{{Workflow: &gate}}) }()
				p := awaitTaskInteraction(t, f.c, run, localipc.ApprovalKind)
				if err := f.c.AnswerWorkflowGate(WorkflowGateAnswerParams{
					WorkflowGateParams: WorkflowGateParams{Workspace: f.workspace, TreeID: root.TreeID, RunID: root.RunID, GateID: "gate", ApprovalID: p.ID},
					Decision:           driver.Deny, Feedback: feedback,
				}); err != nil {
					t.Fatal(err)
				}
				out := <-done
				if len(out) != 1 || out[0].Err != nil || json.Unmarshal([]byte(out[0].Text), &f.page) != nil || strings.Contains(out[0].Text, "PRIVATE") {
					t.Fatal("invalid gate reply")
				}
			}
			if f.page.Report != nil || len(f.page.Reworks) == 0 {
				t.Fatal("feedback returned as a report or no rework offered")
			}
			f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: f.page.Reworks[0].ReviewSeq}, "", false)
			report, _ := json.Marshal(tc.report)
			prompt := f.act(t, step, `{"outputs":[`+artifactDoc+`"text":"revised"}],"report":`+string(report)+`}`, false)
			if !strings.Contains(prompt, `"`+key+`":`+string(encoded)) || strings.Count(prompt, string(encoded)) != 1 {
				t.Fatal("wrong feedback delivery")
			}
			if _, err := f.root.book.Call(f.root.ctx, f.artifact(t, "planet", "doc")); err != nil {
				t.Fatal("report filtering discarded a valid publication", err)
			}
			_, progress := notebookReadPage(t, f.root, "progress", 0)
			if strings.Contains(progress.JSON, "PRIVATE") || strings.Contains(progress.JSON, clean) != (tc.report == clean) {
				t.Fatal("wrong notebook report")
			}
			cold := f.checkPublicAndReplay(t)
			restored, err := f.c.notebookReader(t.Context(), cold).planetReport("planet")
			for _, got := range []*workflowPageReport{f.page.Report, restored} {
				if err != nil || (got != nil) != (tc.report == clean) || got != nil && got.Text != clean {
					t.Fatal("wrong step or restored report", err)
				}
			}
		})
	}
}

func TestWorkflowResultReviewEvidence(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.Planet)
	for _, id := range []string{"planet", "side"} {
		f.act(t, driver.WorkflowAction{Action: "step", NodeID: id}, "draft", false)
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"}, `{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE feedback"}`, false)
	seq := f.page.Reworks[0].ReviewSeq
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: seq}, "", false)
	id := f.root.tasks.Parent.TreeID
	rows := readTree(t, f.log, id)
	for _, tc := range []struct {
		name               string
		registered, grants bool
	}{
		{"registration only", true, false}, {"permission plan only", false, true}, {"before both", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := emptyTree(id)
			for _, row := range rows {
				record, err := decodeVersionedTreeRecord(row, s.interactionVersion)
				if err != nil {
					t.Fatal(err)
				}
				switch r := record.(type) {
				case startRecord:
					r.Binding.HostTools.NotebookRegistered = tc.registered
					if !tc.grants {
						r.WorkflowGrants = nil
					}
					record = r
				case outputRecord:
					if row.Seq == seq {
						missing := r
						missing.WorkflowResult = nil
						for _, writing := range []bool{false, true} {
							if _, _, err := s.projectRow(seq, r, f.c.history, writing); err != nil {
								t.Fatal("bound review rejected", writing, err)
							}
							_, _, err := s.projectRow(seq, missing, f.c.history, writing)
							if (err != nil) != (writing || tc.registered || tc.grants) {
								t.Fatal("wrong unbound review disposition", writing, err)
							}
						}
						if !tc.registered && !tc.grants {
							record = missing
						}
					} else if !tc.grants {
						r.WorkflowResult = nil // No shared ports on these launches.
						record = r
					}
				}
				view, err := s.project(row.Seq, record, f.c.history)
				if err != nil {
					t.Fatal(row.Seq, err)
				}
				s.applyCommitted(view, record, f.c.history, row.At)
			}
			if s.workflow.NextModelFeedbackSeq("planet") != seq {
				t.Fatal("lost the original rework decision")
			}
			var wantErr error
			if tc.registered || tc.grants {
				if text, _, err := f.c.modelReview(t.Context(), s, "planet"); err != nil || text != "PRIVATE feedback" {
					t.Fatal("bound feedback lost", err)
				}
				delete(s.workflowResults, seq)
				wantErr = errStorage
			}
			text, source, err := f.c.modelReview(t.Context(), s, "planet")
			if text != "" || source != nil || err != wantErr {
				t.Fatal("wrong missing feedback disposition", err)
			}
		})
	}
}

func TestWorkflowResultClaudeNotebookApproval(t *testing.T) {
	const tool = "mcp__starscode__task_notebook"
	const summary = "PRIVATE planet summary"
	const output = "PRIVATE inline"
	for _, ask := range []bool{true, false} {
		t.Run(map[bool]string{true: "active ask", false: "inactive ask"}[ask], func(t *testing.T) {
			f := newClaudeCase(t, func(w http.ResponseWriter, input string, _ providerapi.Message) {
				if !strings.HasPrefix(input, "Execute this workflow step") {
					t.Error("unexpected model call")
				}
				writeSelectionReply(w, `{"outputs":[`+artifactDoc+`"text":"`+output+`"}],"report":"`+summary+`"}`)
			})
			actions := append([]claudeAction{{Init: "default"}}, claudeTask("step", "run", 1,
				claudeFrame{"action": "step", "state_seq": "1", "node_id": "planet"})...)
			actions = append(actions, claudeAction{Reply: "step"})
			args := claudeFrame{"action": "read", "section": "progress"}
			if ask {
				actions = append(actions, claudeHostCall("task_notebook", "denied", "no-approval", 2, args)...)
				approval := claudeRequest("approve", tool, args)
				approval[1].Frame["request"].(claudeFrame)["mcp_server"] = claudeFrame{"name": "starscode", "source": "sdk"}
				actions = append(actions, claudeAction{Reply: "denied"}, approval[0], approval[1], claudeAction{Reply: "approve"},
					claudeHostCall("task_notebook", "read", "approve", 3, args)[1], claudeAction{Reply: "read"})
			}
			f.script(t, append(actions, claudeResult("completed"))...)
			scenario, _ := json.Marshal(claudeFrame{"Mode": "turn-script", "AuthRoot": f.authRoot(claudeInstance),
				"TaskRule": claudeFrame{"behavior": "ask", "rule": tool, "notInEffect": !ask}})
			f.write(t, "fixture-scenario.json", string(scenario))

			star, planet := treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "review")
			star.Binding = agentprofile.Binding{Driver: "claude", Model: claudeModel}
			planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
			save := workflowForCore(t, f.config, star, planet)
			g := &save.Workflow
			g.Nodes, g.Edges, g.TerminalIDs = g.Nodes[1:], g.Edges[:1], []string{"planet"}
			g.Nodes[1].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
			g.Limits.MaxTotalAttempts = 2
			c := f.open(t, f.log)
			ref := savePermissionGraph(t, c, save)
			plan := permissionReport(t, c, localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, ShareTaskReports: true})
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "start", PromptLanguage: "en",
				ShareTaskReports: true, AcceptedPermissionDigest: plan.Digest})
			if err != nil {
				t.Fatal(err)
			}
			if ask {
				p := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
				if err := answerFixture(c, p, "allow"); err != nil {
					t.Fatal(err)
				}
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)
			replies := f.decisions(t)
			if len(replies) != map[bool]int{true: 4, false: 1}[ask] {
				t.Fatal("unexpected Claude response count", len(replies))
			}
			reply := claudeTaskReply(t, replies[0], "step", "1", false)
			var page workflowPage
			if json.Unmarshal([]byte(reply["result"]), &page) != nil || !page.CanComplete ||
				(len(page.Inline) == 1) == ask || !ask && page.Inline[0].Text != output ||
				(page.Report != nil) == ask || page.Report != nil && page.Report.Text != summary {
				t.Fatal("step ignored the effective notebook policy")
			}
			if ask && (claudeTaskReply(t, replies[1], "denied", "2", true)["error"] != string(driver.PermissionUnsupported) ||
				!strings.Contains(claudeHostReply(t, replies[3], "read", "3", false), summary)) {
				t.Fatal("explicit report read did not honor its own approval")
			}
			for _, row := range readTree(t, f.log, run.TreeID) {
				if row.Type == workflowArtifactRead || bytes.Contains(row.Payload, []byte("PRIVATE")) {
					t.Fatal("private report or unacknowledged delivery reached the event log", row.Seq)
				}
			}
		})
	}
}

func TestWorkflowResultNativeToolChain(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	var afterStep atomic.Int64
	var received atomic.Bool
	// Use the real Native runner, tool registry, admission, storage and
	// supervisor result envelope. Only the model itself is local test data.
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		if strings.HasPrefix(input, "Execute this workflow step") {
			if hasSchedulerTool(req, "task_notebook") || !strings.Contains(input, "standalone reviews") {
				t.Error("invalid planet tool scope or instructions")
			}
			writeSelectionReply(w, `{"outputs":[`+artifactDoc+`"text":"PRIVATE 原文"}],"report":"PRIVATE summary"}`)
			return
		}
		var page workflowPage
		switch last.ToolCallID {
		case "":
			if !hasSchedulerTool(req, "task_notebook") || json.Unmarshal([]byte(input), &page) != nil || !strings.Contains(page.Supervision, "read_artifact") {
				t.Error("wrong root tool scope")
			}
			writeSelectionReply(w, "", worktreeTask("run", fmt.Sprintf(`{"action":"step","state_seq":"%d","node_id":"planet"}`, page.StateSeq)))
		case "run":
			var wrap map[string]string
			if json.Unmarshal([]byte(last.Content), &wrap) != nil || json.Unmarshal([]byte(wrap["result"]), &page) != nil ||
				page.Report == nil || page.Report.Text != "PRIVATE summary" || len(page.Inline) != 1 || page.Inline[0].Text != "PRIVATE 原文" || len(page.Artifacts) != 1 {
				t.Error("missing authorized report or inline output on step")
				writeSelectionReply(w, "stop")
				return
			}
			afterStep.Store(page.StateSeq)
			out := page.Artifacts[0]
			args := fmt.Sprintf(`{"action":"read_artifact","node_id":%q,"attempt_no":%d,"port_id":%q,"sha256":%q}`, out.NodeID, out.AttemptNo, out.PortID, out.SHA256)
			writeSelectionReply(w, "", worktreeTool("task_notebook", "inspect", args))
		case "inspect":
			var artifact workflowArtifactPage
			if json.Unmarshal([]byte(last.Content), &artifact) != nil || artifact.Text != "PRIVATE 原文" || artifact.NextOffset != 0 {
				t.Error("missing full requested text")
			}
			received.Store(true)
			writeSelectionReply(w, "", worktreeTask("finish", fmt.Sprintf(`{"action":"complete","state_seq":"%d"}`, afterStep.Load())))
		case "finish":
			writeSelectionReply(w, "done")
		default:
			t.Error("unexpected tool result")
			writeSelectionReply(w, "stop")
		}
	})
	writeTaskTreeConfig(t, config, provider.URL, schedulerChat(1, 2, 4, 16))
	log := memorySQLite(t)
	c := startTestCore(t, config, newTestListener(), log, openNative)
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, "supervise"), treeProfileTemplate(workflow.Planet, "review"))
	g := &save.Workflow
	g.Nodes, g.Edges, g.TerminalIDs = g.Nodes[1:], g.Edges[:1], []string{"planet"}
	g.Nodes[1].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	ref := savePermissionGraph(t, c, save)
	grant := permissionReport(t, c, localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref, ShareTaskReports: true})
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start", PromptLanguage: "en", ShareTaskReports: true, AcceptedPermissionDigest: grant.Digest})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	finished := tree.state.workflow.Completed
	tree.mu.Unlock()
	if !finished || !received.Load() {
		t.Fatal("Native supervisor did not read the artifact and finish")
	}
	var receipts int
	for _, row := range readTree(t, log, run.TreeID) {
		if row.Type == workflowArtifactRead {
			receipts++
		}
		if bytes.Contains(row.Payload, []byte("PRIVATE")) {
			t.Fatal("private body reached the event log", row.Type)
		}
	}
	if receipts != 1 {
		t.Fatalf("Native short output and reread produced %d receipts", receipts)
	}
}

func TestPlanetFailureSettlement(t *testing.T) {
	for _, mode := range []string{"confirmed", "unconfirmed", "failed", "cancelled", "budget", "active time"} {
		t.Run(mode, func(t *testing.T) {
			config, dir, log := t.TempDir(), t.TempDir(), memorySQLite(t)
			save := supplementGraph(t, config, false)
			var writes atomic.Int32
			hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, head int64, kind string, data json.RawMessage) (session.TreeEvent, error) {
				if kind != driverOutput || !bytes.Contains(data, []byte("planet_failure")) {
					return appendFixtureEvent(log, ctx, id, head, kind, data)
				}
				writes.Add(1)
				if mode == "failed" {
					return session.TreeEvent{}, errStorage
				}
				row, err := appendFixtureEvent(log, ctx, id, head, kind, data)
				if err == nil {
					err = session.ErrTreeCommitUnknown
				}
				return row, err
			}, confirm: func(ctx context.Context, id string, row session.TreeEvent) (session.TreeEvent, error) {
				if mode == "unconfirmed" {
					return session.TreeEvent{}, session.ErrTreeCommitUnknown
				}
				return log.ConfirmEvent(ctx, id, row)
			}}
			c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: savePermissionGraph(t, c, save), Input: "go", PromptLanguage: "en"})
			if err != nil {
				t.Fatal(err)
			}
			root := supplementCall(t, calls)
			tree := c.tree(run.TreeID)
			defer c.releaseTree(tree)
			step := supplementStep(root.tasks.Parent.Seq, nil)
			start := step.RunWorkflow
			step.RunWorkflow = func(ctx context.Context, n AdmittedNode, in string, create bool, opts driver.TurnOptions) (string, error) {
				if _, err := start(ctx, n, in, create, opts); err != nil {
					return "", err
				}
				if mode == "budget" {
					return "", driver.TaskBudgetExceeded
				}
				if mode == "active time" {
					return "", driver.Cancellation{At: time.Now(), Cause: driver.TaskBudgetExceeded}
				}
				for i, purpose := range []string{"", "compact"} {
					if err := opts.ModelCall.Start("", "", purpose, false); err != nil {
						return "", err
					}
					opts.Emit(driver.Event{Type: "usage", Purpose: purpose, Usage: &providerapi.Usage{Reported: providerapi.UsageOutput, OutputTokens: providerapi.TokenCount(i)}})
				}
				tree.mu.Lock()
				limit := tree.state.calls[n.TaskID].mainBudget.MaxTokens
				tree.mu.Unlock()
				if mode == "cancelled" {
					if err := c.CancelSubtree(n.ParentRef); err != nil {
						t.Error(err)
					}
				}
				return "", &driver.PlanetTruncation{MaxOutputTokens: limit, OutputTokens: new(providerapi.TokenCount)}
			}
			out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{step})
			tree.mu.Lock()
			defer tree.mu.Unlock()
			detail := tree.state.planetFailureFor("planet")
			if mode == "cancelled" {
				if writes.Load() != 0 || detail != nil || tree.state.workflow.Nodes["planet"].Status != workflow.NodeCancelled {
					t.Fatal("cancelled planet published a failure")
				}
				return
			}
			if writes.Load() != 1 {
				t.Fatalf("terminal writes = %d, got %+v, %v", writes.Load(), out, err)
			}
			if mode == "unconfirmed" || mode == "failed" {
				if detail != nil || len(out) != 0 || err == nil {
					t.Fatalf("published without confirmation: %+v, %v", out, err)
				}
			} else if detail == nil || err != nil || len(out) != 1 || out[0].Err != driver.SelectionError(detail.Reason) ||
				(mode == "confirmed" && (detail.OutputTokens == nil || *detail.OutputTokens != 0 || !strings.Contains(out[0].Text, "Reported output 0 tokens"))) {
				t.Fatalf("lost confirmed failure: %+v, %+v, %v", detail, out, err)
			}
		})
	}
}

func TestWorkflowResultNativeTruncatedRetry(t *testing.T) {
	const step = `{"action":"step","state_seq":"%d","node_id":"planet"}`
	const body = "PRIVATE delivery"
	for _, tc := range []struct{ name, usage, output, reasoning string }{
		{"reported", `{"completion_tokens":37,"completion_tokens_details":{"reasoning_tokens":9}}`, "37", "9"},
		{"zero output", `{"completion_tokens":0}`, "0", ""},
		{"zero reasoning", `{"completion_tokens_details":{"reasoning_tokens":0}}`, "", "0"},
		{"unreported", `{}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeWorktreeFixture(t, filepath.Join(dir, "probe.txt"), "local evidence")
			var afterStep atomic.Int64
			provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
				retry := req.Model == "planet" && strings.Contains(input, `"attempt_no":2`)
				for _, msg := range req.Messages {
					if strings.Contains(msg.Content, "PRIVATE ") || !retry && strings.Contains(msg.Content, "previous output was truncated") {
						t.Errorf("private content or misplaced retry hint in %s request", req.Model)
					}
				}
				if retry {
					if !strings.Contains(input, "previous output was truncated") || !strings.Contains(input, "prior tool effects") || !strings.Contains(input, "complete JSON") {
						t.Error("missing planet retry guidance")
					}
					writeSelectionReply(w, `{"outputs":[`+artifactDoc+`"text":"`+body+`"}],"report":"PRIVATE summary"}`)
					return
				}
				if req.Model == "planet" {
					w.Header().Set("Content-Type", "text/event-stream")
					if last.ToolCallID == "" {
						// This earlier call's counters must not enter the truncation hint.
						fmt.Fprint(w, `data: {"choices":[],"usage":{"completion_tokens":71,"completion_tokens_details":{"reasoning_tokens":13}}}`+"\n\n")
						writeSelectionReply(w, "", worktreeTool("read", "probe", `{"path":"probe.txt"}`))
						return
					}
					if last.ToolCallID != "probe" || !strings.Contains(last.Content, "local evidence") {
						t.Error("missing first call's tool result")
					}
					fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":"PRIVATE partial"},"finish_reason":"length"}],"usage":%s}`+"\n\ndata: [DONE]\n\n", tc.usage)
					return
				}

				var page workflowPage
				var wrap map[string]string
				if last.ToolCallID == "run" || last.ToolCallID == "retry" {
					if json.Unmarshal([]byte(last.Content), &wrap) != nil || json.Unmarshal([]byte(wrap["result"]), &page) != nil || page.Report != nil {
						t.Errorf("invalid or ungranted step result: %s", last.Content)
						writeSelectionReply(w, "stop")
						return
					}
				}
				switch last.ToolCallID {
				case "":
					if !hasSchedulerTool(req, "task_notebook") || json.Unmarshal([]byte(input), &page) != nil ||
						!strings.Contains(page.Supervision, "Sharing is off") || strings.Contains(page.Supervision, "read_artifact") {
						t.Error("wrong supervisor scope with sharing off")
					}
					writeSelectionReply(w, "", worktreeTask("run", fmt.Sprintf(step, page.StateSeq)))
				case "run":
					hint := page.Supervision
					if wrap["error"] != string(driver.OutputTruncated) || page.CanComplete || page.Blocked != nil ||
						page.RemainingAttempts != 1 || page.RemainingRetries["planet"] != 1 || len(page.Ready) != 1 || page.Ready[0] != "planet" ||
						!strings.Contains(hint, "truncated output") || !strings.Contains(hint, "Tell the user") || !strings.Contains(hint, "Retry with step") {
						t.Errorf("wrong truncation result: %s", last.Content)
						writeSelectionReply(w, "stop")
						return
					}
					for label, want := range map[string]string{"Requested output budget ": "1024", "Reported output ": tc.output, "Reported reasoning ": tc.reasoning} {
						_, value, found := strings.Cut(hint, label)
						if found != (want != "") || found && !strings.HasPrefix(value, want+" tokens") {
							t.Errorf("expected %q = %q in %q", label, want, hint)
						}
					}
					writeSelectionReply(w, "", worktreeTask("retry", fmt.Sprintf(step, page.StateSeq)))
				case "retry":
					if wrap["error"] != "" || !page.CanComplete || len(page.Artifacts) != 1 {
						t.Errorf("retry did not deliver: %s", last.Content)
						writeSelectionReply(w, "stop")
						return
					}
					out := page.Artifacts[0]
					if !out.Valid || out.NodeID != "planet" || out.PortID != "doc" || out.AttemptNo != 2 || out.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
						t.Errorf("wrong published version: %+v", out)
					}
					afterStep.Store(page.StateSeq)
					args := fmt.Sprintf(`{"action":"read_artifact","node_id":%q,"attempt_no":%d,"port_id":%q,"sha256":%q}`, out.NodeID, out.AttemptNo, out.PortID, out.SHA256)
					writeSelectionReply(w, "", worktreeTool("task_notebook", "inspect", args))
				case "inspect":
					if last.Content != `{"error":"task_notebook_failed"}` {
						t.Errorf("unexpected artifact response: %s", last.Content)
					}
					writeSelectionReply(w, "", worktreeTool("task_notebook", "save", `{"action":"write","section":"notes","expected_version":0,"text":"verified status"}`))
				case "save":
					writeSelectionReply(w, "", worktreeTool("task_notebook", "read", `{"action":"read","section":"overview"}`))
				case "read":
					var book notebookPage
					if json.Unmarshal([]byte(last.Content), &book) != nil || book.Section != "overview" || !strings.Contains(last.Content, "verified status") {
						t.Errorf("ordinary notebook unavailable: %s", last.Content)
					}
					writeSelectionReply(w, "", worktreeTask("finish", fmt.Sprintf(`{"action":"complete","state_seq":"%d"}`, afterStep.Load())))
				case "finish":
					writeSelectionReply(w, "done")
				default:
					t.Errorf("unexpected tool result %q", last.ToolCallID)
					writeSelectionReply(w, "stop")
				}
			})
			writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
				"options":{"baseURL":%q},"models":{"model":{},"planet":{"maxTokens":1024}}}},"mcp":{"enabled":false},"chat":%s}`, provider.URL, schedulerChat(1, 2, 4, 16)))
			log, l := memorySQLite(t), newTestListener()
			c := startTestCore(t, config, l, log, openNative)
			planet := treeProfileTemplate(workflow.Planet, "review")
			planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/planet"}
			save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, "supervise"), planet)
			g := &save.Workflow
			g.Nodes, g.Edges, g.TerminalIDs = g.Nodes[1:], g.Edges[:1], []string{"planet"}
			g.Nodes[1].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
			g.Limits = workflow.Limits{DefaultNodeRetries: 1, MaxTotalAttempts: 3} // Star, first step, then one retry.
			ref := savePermissionGraph(t, c, save)
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, MainModel: "test/model", Input: "start", PromptLanguage: "en"})
			if err != nil {
				t.Fatal(err)
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)
			_, state, _ := supplementView(t, c, localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID})
			if !state.Completed {
				t.Fatal("workflow did not complete after retry")
			}
			checkTruncatedRetryHistory(t, c, l, log, dir, run.TreeID, tc.output, tc.reasoning)
		})
	}
}

func checkTruncatedRetryHistory(t *testing.T, c *Core, l *testListener, log *session.SQLiteStore, dir, tree, output, reasoning string) {
	t.Helper()
	s := emptyTree(tree)
	var calls []int64
	var p localipc.TaskHistoryParams
	for _, row := range readTree(t, log, tree) {
		record, err := decodeVersionedTreeRecord(row, s.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		if m, ok := record.(modelCallRecord); ok && m.TaskID != tree && m.Purpose == "workflow" {
			calls = append(calls, row.Seq)
		}
		out, _ := record.(outputRecord)
		if f := out.PlanetFailure; f != nil {
			if len(calls) != 2 || f.CallSeq != calls[1] || !f.CheckToolEffects || f.MaxOutputTokens != 1024 || s.planetFailureFor("planet") != nil {
				t.Fatalf("wrong call or premature publication: %+v, calls %v", f, calls)
			}
			for _, writing := range []bool{false, true} {
				bad, detail := out, *f
				detail.CallSeq, bad.PlanetFailure = calls[0], &detail
				if _, _, err := s.projectRow(row.Seq, bad, c.history, writing); err == nil {
					t.Fatal("allowed earlier call", writing)
				}
				detail = *f
				detail.OutputTokens = new(int64(71))
				if _, _, err := s.projectRow(row.Seq, bad, c.history, writing); err == nil {
					t.Fatal("allowed earlier call's counters", writing)
				}
			}
			old := out
			old.PlanetFailure = nil
			if s.planetFailure(old, driver.OutputTruncated) != nil ||
				s.planetFailure(old, providerapi.WithFailure(workflow.ErrInvalid, out.Failure)) != nil {
				t.Fatal("inferred truncation or overrode a provider failure")
			}
			if _, err := s.project(row.Seq, old, c.history); err != nil {
				t.Fatal("old v2 row rejected", err)
			}
			p = localipc.TaskHistoryParams{Workspace: dir, TreeID: tree, TaskID: out.Event.TaskID, HeadSeq: row.Seq, AdmissionSeq: out.AdmissionSeq}
		}
		view, err := s.project(row.Seq, record, c.history)
		if err != nil {
			t.Fatal(row.Type, err)
		}
		s.applyCommitted(view, record, c.history, row.At)
		if out.PlanetFailure != nil {
			attempt, err := s.workflow.NextAttempt("planet")
			if err != nil || s.retryAfterTruncation(attempt) == nil {
				t.Fatal("committed truncation missing on replay", err)
			}
			s.workflowReworkSeq = row.Seq + 1
			if s.retryAfterTruncation(attempt) != nil {
				t.Fatal("hint crossed rework")
			}
			s.workflowReworkSeq = 0
			attempt.Inputs = append(attempt.Inputs, workflow.Input{AttemptNo: 2})
			if s.retryAfterTruncation(attempt) != nil {
				t.Fatal("hint crossed input versions")
			}
		}
	}
	if len(calls) != 3 || p.TaskID == "" || s.workflow.Nodes["planet"].TaskID != p.TaskID || s.planetFailureFor("planet") != nil {
		t.Fatal("re-admitted task retained old failure", calls)
	}
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupWorkflows)
	for _, include := range []bool{false, true} {
		p.IncludePlanetFailure = include
		page := resultWire[localipc.TaskHistoryResult](t, callWire(t, peer, "history", localipc.TaskHistory, p), "history").TaskHistory
		end := page.Records[len(page.Records)-1]
		if end.Seq != p.HeadSeq || end.Failure.Code != "response_invalid" || (end.PlanetFailure != nil) != include {
			t.Fatalf("incorrect historical projection: %+v", end)
		}
		if f := end.PlanetFailure; f != nil {
			matches := func(got *int64, want string) bool {
				return got == nil && want == "" || got != nil && fmt.Sprint(*got) == want
			}
			if !matches(f.OutputTokens, output) || !matches(f.ReasoningTokens, reasoning) {
				t.Fatalf("wrong reported counts: %+v", f)
			}
		}
	}
}
