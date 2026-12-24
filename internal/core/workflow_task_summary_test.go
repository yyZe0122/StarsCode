package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func taskSummaryGraph(t *testing.T, config string, planets ...string) localipc.WorkflowSaveParams {
	t.Helper()
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "review"))
	w := &save.Workflow
	star, planet := w.Nodes[1], w.Nodes[2]
	star.NodeID = "lead"
	star.Outputs = []workflow.Port{{PortID: "task_summary", TypeID: "task_summary", Modality: "text"}}
	planet.Inputs = star.Outputs
	planet.Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	w.Nodes, w.Edges, w.TerminalIDs = []workflow.Node{star}, nil, planets
	for _, id := range planets {
		planet.NodeID = id
		w.Nodes = append(w.Nodes, planet)
		w.Edges = append(w.Edges, workflow.Edge{EdgeID: id, Kind: workflow.Delegate, From: star.NodeID, To: id},
			workflow.Edge{EdgeID: "input-" + id, Kind: workflow.Artifact, From: star.NodeID, To: id, OutputPort: "task_summary", InputPort: "task_summary"})
	}
	return save
}

func (f *resultWorkflow) seedSummary(t *testing.T, source, value string) driver.NotebookArgs {
	t.Helper()
	if !f.page.CanSeed || len(f.page.SeedOutputs) != 1 {
		t.Fatal("missing seed declaration")
	}
	p := f.page.SeedOutputs[0]
	raw, _ := json.Marshal([]map[string]string{{"port_id": p.PortID, "type_id": p.TypeID, "modality": p.Modality, source: value}})
	f.act(t, driver.WorkflowAction{Action: "seed", Outputs: raw}, "", false)
	if f.page.CanSeed || len(f.page.Inline) != 0 || f.result.Recall != nil || strings.Contains(f.result.Text, "PRIVATE") || strings.Contains(f.result.Text, value) {
		t.Fatal("seed repeated or automatically returned its body")
	}
	return f.artifact(t, f.page.StarID, p.PortID)
}

func (f *resultWorkflow) readSummary(t *testing.T, ref driver.NotebookArgs, text string) {
	t.Helper()
	for offset := 0; ; {
		raw, _ := json.Marshal(workflowArtifactRequest{"read_artifact", ref.NodeID, ref.AttemptNo, ref.PortID, ref.SHA256, offset})
		args, err := driver.ParseNotebookCall(raw, true)
		if err != nil {
			t.Fatal(err)
		}
		part, err := f.root.book.Call(f.root.ctx, args)
		var p workflowArtifactPage
		if err != nil || part.Received != nil || strings.Contains(part.JSON, "\"result_seq\"") ||
			len(part.JSON) > driver.MaxNotebookResultBytes || json.Unmarshal([]byte(part.JSON), &p) != nil ||
			p.NodeID != ref.NodeID || p.AttemptNo != ref.AttemptNo || p.PortID != ref.PortID || p.SHA256 != ref.SHA256 ||
			p.Offset != offset || p.Text == "" || !utf8.ValidString(p.Text) || !strings.HasPrefix(text[offset:], p.Text) {
			t.Fatalf("invalid self-read at %d: %v", offset, err)
		}
		offset += len(p.Text)
		if p.NextOffset == 0 && offset == len(text) {
			return
		}
		if p.NextOffset != offset || offset >= len(text) {
			t.Fatalf("wrong self-read cursor %d after %d bytes", p.NextOffset, offset)
		}
	}
}

type workflowArtifactReadLog struct {
	*session.SQLiteStore
	reads map[session.TreeArtifactRef]int
}

func (l *workflowArtifactReadLog) ReadTreeArtifact(ctx context.Context, ref session.TreeArtifactRef) (string, error) {
	l.reads[ref]++
	return l.SQLiteStore.ReadTreeArtifact(ctx, ref)
}

func TestWorkflowTaskSummarySharedInput(t *testing.T) {
	config := t.TempDir()
	ids := []string{"alpha", "beta", "gamma", "delta"}
	log := &workflowArtifactReadLog{historyDiskLog(t, config), make(map[session.TreeArtifactRef]int)}
	f := launchResultWorkflowWithStores(t, config, t.TempDir(), true, taskSummaryGraph(t, config, ids...), log, session.NewMemory())
	const summary, reply = "PRIVATE common objective", "identical review"
	seed := f.seedSummary(t, "text", summary)
	for _, id := range ids {
		prompt := f.act(t, driver.WorkflowAction{Action: "step", NodeID: id}, reply, false)
		if !strings.Contains(prompt, summary) || strings.Contains(f.result.Text, summary) {
			t.Fatal("shared input missing from admission or echoed to supervisor", id)
		}
	}
	// All four planets have the same digest but distinct immutable copies.
	// The seed is both a supervisor output and an input to every planet.
	for range 2 {
		clear(log.reads)
		f.page = supplementAction(t, f.root, driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "state"}}, true)
		if !f.page.CanComplete || len(f.page.Artifacts) != 5 || len(log.reads) != 5 {
			t.Fatalf("incomplete state or merged copies: %+v", log.reads)
		}
		for _, a := range f.page.Artifacts {
			ref := session.TreeArtifactRef{TreeID: f.root.tasks.Parent.TreeID, NodeID: a.NodeID, AttemptNo: a.AttemptNo,
				PortID: a.PortID, SHA256: a.SHA256, Bytes: a.Bytes}
			if a.Delivery != "readable" || log.reads[ref] != 1 {
				t.Fatalf("%+v: delivery %q, reads %d", ref, a.Delivery, log.reads[ref])
			}
		}
	}
	doc := f.artifact(t, ids[0], "doc")
	page, err := f.root.book.Call(f.root.ctx, doc)
	if err != nil || !strings.Contains(page.JSON, reply) || page.Received == nil || page.Received() != nil {
		t.Fatal("missing planet delivery", err)
	}
	f.readSummary(t, f.artifact(t, f.page.StarID, "task_summary"), summary)
	f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	rebuilt := f.rebuilt(t)
	f.requireDelivery(t, rebuilt, seed, "readable", 0)
	f.requireDelivery(t, rebuilt, doc, "delivered", 0)
	f.requireDelivery(t, rebuilt, f.artifact(t, ids[1], "doc"), "readable", 0)
	if strings.Contains(rebuilt, summary) || strings.Contains(f.result.Text, summary) {
		t.Fatal("summary appeared without an explicit read")
	}
	seq := f.page.StateSeq
	f.act(t, driver.WorkflowAction{Action: "ask", NodeID: seed.NodeID, AttemptNo: seed.AttemptNo, PortID: seed.PortID, Question: "What changed?"}, "", true)
	if f.result.Err != askUndelivered || f.page.StateSeq != seq {
		t.Fatal("supervisor input allowed a follow-up", f.result.Err)
	}
	check := driver.WorkflowCheck{RequirementSeq: 1, Verdict: "verified", Basis: "checked the review",
		EvidenceRef: &driver.WorkflowEvidenceRef{NodeID: seed.NodeID, AttemptNo: seed.AttemptNo, PortID: seed.PortID}}
	f.act(t, driver.WorkflowAction{Action: "complete", Checks: []driver.WorkflowCheck{check}}, "", true)
	cold := f.checkPublicAndReplay(t)
	if f.page.StateSeq != seq || !f.page.CanComplete || f.page.Acceptance != nil || len(cold.notebook.artifacts) != 1 ||
		!cold.workflowArtifactDelivered(doc.NodeID, doc.AttemptNo, doc.PortID, doc.SHA256) || cold.workflow.ResultSeq(seed.NodeID) != 0 {
		t.Fatal("self-read contributed a receipt or acceptance evidence")
	}

	// A previous read cannot keep either the seed or its consumers visible.
	f.c.configMu.Lock()
	f.c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(summary))
	f.c.invalidateQuotasLocked()
	f.c.configMu.Unlock()
	f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	rebuilt = f.rebuilt(t)
	f.requireDelivery(t, rebuilt, seed, "reference_only", 0)
	f.requireDelivery(t, rebuilt, doc, "reference_only", 0)
	f.deny(t, seed)
	f.deny(t, doc)
}

func TestWorkflowTaskSummaryRecovery(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	store := session.NewMemory()
	f := launchResultWorkflowWithStores(t, config, dir, false, taskSummaryGraph(t, config, "planet"), historyDiskLog(t, config), store)
	root := f.root.tasks.Parent
	f.root.finish <- errors.New("interrupted before seed")
	waitTaskLease(t, f.c, localipc.StartTurnResult{TreeID: root.TreeID, RunID: root.RunID})
	if err := f.c.Close(); err != nil {
		t.Fatal(err)
	}
	f.c, f.l, f.calls = startTaskTreeCore(t, config, f.log, store)
	view, _, pending := supplementView(t, f.c, localipc.WorkflowSupplementParams{Workspace: dir, TreeID: root.TreeID})
	if pending == nil {
		t.Fatal("missing seed recovery decision")
	}
	if err := f.c.WorkflowDecide(localipc.WorkflowDecideParams{Workspace: dir, TreeID: root.TreeID, PendingID: pending.PendingID,
		ExpectedStateSeq: view.StateSeq, Action: "continue", PromptLanguage: "zh"}); err != nil {
		t.Fatal(err)
	}
	f.next(t)
	text := "中PRIVATE objective" + strings.Repeat("中文<>&\n\\\"", 900)
	seed := f.seedSummary(t, "text", text)
	f.root.finish <- nil
	f.next(t)
	if seed.AttemptNo != 2 || f.page.CanSeed || f.page.Access.Sharing || f.page.Access.Reports || f.page.Access.ArtifactScope != "task_summary" ||
		f.page.Usage["read_artifact"] == "" || strings.Contains(f.root.request.Input, "PRIVATE") {
		t.Fatal("wrong supervisor scope on automatic successor", f.page.Access)
	}
	f.requireDelivery(t, f.rebuilt(t), seed, "readable", 0)
	f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	ref := f.artifact(t, f.page.StarID, "task_summary")
	if ref != seed {
		t.Fatal("state replaced the publishing attempt")
	}
	f.readSummary(t, ref, text)
	for _, bad := range []driver.NotebookArgs{
		{Action: ref.Action, NodeID: ref.NodeID, AttemptNo: 3, PortID: ref.PortID, SHA256: ref.SHA256},
		{Action: ref.Action, NodeID: ref.NodeID, AttemptNo: 2, PortID: ref.PortID, SHA256: strings.Repeat("0", 64)},
	} {
		if result, err := f.root.book.Call(f.root.ctx, bad); err != driver.NotebookArtifactStale || result.JSON != "" {
			t.Fatal("wrong summary version", err)
		}
	}
	bad := ref
	bad.Offset = 1
	f.deny(t, bad)
	head := executionHead{session.TreeSummary{TreeID: root.TreeID}, taskTreeView(t, f.c, root.TreeID).Seq}
	cold, err := f.c.replayExecution(t.Context(), head, func(*treeState, session.TreeEvent, any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	q := f.c.notebookReader(t.Context(), cold)
	restored, err := q.render(driver.MaxNotebookContextBytes)
	if err != nil {
		t.Fatal(err)
	}
	f.requireDelivery(t, restored, seed, "readable", 0)
	p, err := q.readArtifact(cold.workflow.Root, ref)
	if err != nil || p.NextOffset == 0 || !strings.HasPrefix(text, p.Text) || cold.workflow.Nodes[ref.NodeID].AttemptNo != 3 ||
		len(cold.notebook.artifacts) != 0 || cold.taskSummary == nil || cold.taskSummary.source != "text" {
		t.Fatal("lost publishing attempt or invented a receipt during replay", err)
	}
	cold.selection.Permission &^= driver.Task
	if _, err := f.c.notebookReader(t.Context(), cold).readArtifact(cold.workflow.Root, ref); err != driver.NotebookFailed {
		t.Fatal("readable after losing task permission", err)
	}
}

func TestWorkflowTaskSummaryRefusals(t *testing.T) {
	for _, scenario := range []string{"path", "sensitive", "other type"} {
		t.Run(scenario, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			save := taskSummaryGraph(t, config, "planet")
			source, value := "text", "PRIVATE objective"
			var want error = driver.NotebookFailed
			switch scenario {
			case "path":
				writeWorktreeFixture(t, filepath.Join(dir, "summary.txt"), value)
				source, value, want = "path", "summary.txt", driver.NotebookSummaryUnavailable
			case "sensitive":
				value = "Authorization: Bearer hidden-value"
			case "other type":
				save.Workflow.Nodes[0].Outputs[0].TypeID = "draft"
			}
			f := launchResultWorkflow(t, config, dir, false, save)
			before := f.checkPublicAndReplay(t)
			ref := f.seedSummary(t, source, value)
			f.requireDelivery(t, f.rebuilt(t), ref, "reference_only", 0)
			if result, err := f.root.book.Call(f.root.ctx, ref); err != want || result.JSON != "" || result.Received != nil {
				t.Fatal("unsafe summary read or diagnosis", err)
			}
			if source != "path" {
				return
			}
			cold := f.checkPublicAndReplay(t)
			if cold.taskSummary == nil || cold.taskSummary.source != "path" {
				t.Fatal("path provenance not retained")
			}
			// Replay the same publication without provenance. Its valid digest
			// and immutable copy cannot establish that it was sent inline.
			row := workflowSeedRecord{Root: recordWorkflowCall(before.workflow.Root), Outputs: cold.workflow.Nodes[ref.NodeID].Outputs}
			projectProfileRow(t, before, workflowSeeded, row, true)
			q := f.c.notebookReader(t.Context(), before)
			if p, err := q.readArtifact(before.workflow.Root, ref); err != driver.NotebookSummaryUnavailable || p.Text != "" {
				t.Fatal("missing source treated as inline", err)
			}
		})
	}
}
