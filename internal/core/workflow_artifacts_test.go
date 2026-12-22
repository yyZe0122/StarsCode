package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const artifactDoc = `{"port_id":"doc","type_id":"draft","modality":"text",`

func artifactFixture(t *testing.T, persistent bool) (*Core, *treeState, ParentRef) {
	t.Helper()
	id := session.NewID()
	start, child, _ := workflowTreeFixture(t, id)
	g := start.WorkflowGraph
	// Make the gate an ordinary reviewer with the same outgoing rework edge.
	for i := range g.Nodes {
		n := &g.Nodes[i]
		switch n.Kind {
		case workflow.HumanGate:
			n.Kind, n.ProfileRef, n.MaxRetries = workflow.Planet, &child.Profile.Ref, new(int)
		case workflow.Star:
			n.Outputs = append(n.Outputs, workflow.Port{PortID: "meta", TypeID: "draft", Modality: "text"})
		}
	}
	g.Edges = append(g.Edges, workflow.Edge{EdgeID: "verify", Kind: workflow.Delegate, From: "star", To: "gate"})
	g.Profiles = []workflow.ExecutionProfile{g.Profile("gate"), g.Profile("star")}
	s := emptyTree(id)
	projectProfileRow(t, s, runStarted, start, true)
	c := &Core{configDir: t.TempDir(), log: memorySQLite(t), ephemeral: !persistent}
	if persistent {
		c.configDir = filepath.Join(s.workspace, "private-host")
		if err := os.Mkdir(c.configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		c.log = worktreeFixtureLog(t, c.configDir)
	}
	ctx, err := start.Input.appendContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appendFixtureEvent(c.log, ctx, id, 0, runStarted, claudeRow(t, runStarted, start).Payload); err != nil {
		t.Fatal(err)
	}
	s.nodes[child.TaskID] = taskNode{parent: id}
	return c, s, ParentRef{TreeID: id, RunID: start.RunID, TaskID: child.TaskID, Seq: 3}
}

func artifactAdmitWriter(t *testing.T, c *Core, s *treeState, call ParentRef) []workflow.Input {
	t.Helper()
	ctx := t.Context()
	meta := strings.Replace(artifactDoc, `"doc"`, `"meta"`, 1) + `"text":"中"}`
	seed := func(size int) json.RawMessage {
		return json.RawMessage("[" + meta + "," + artifactDoc + `"text":"` + strings.Repeat("x", size) + `"}]`)
	}
	r := s.workflow
	if _, err := c.publishWorkflowSeed(ctx, s, r.Root, seed(workflow.MaxPublicationBytes-2)); err == nil {
		t.Fatal("accepted oversized seed")
	}
	out, err := c.publishWorkflowSeed(ctx, s, r.Root, seed(workflow.MaxPublicationBytes-3))
	if err != nil || len(out) != 2 || out[0].PortID != "doc" || !r.Actions().CanSeed {
		t.Fatalf("seed changed projection or lost a port: %v", err)
	}
	r, err = r.Seed(2, r.Root, out)
	if err != nil {
		t.Fatal(err)
	}
	a, err := r.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	s.workflow, err = r.Admit(call.Seq, r.Root, call.TaskID, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.publishWorkflowSeed(ctx, s, r.Root, seed(1)); !errors.Is(err, workflow.ErrConflict) {
		t.Fatal("seed repeated")
	}
	return s.workflow.Nodes["write"].Inputs
}

func TestWorkflowArtifactPublication(t *testing.T) {
	ctx := t.Context()
	c, s, child := artifactFixture(t, false)
	inputs := artifactAdmitWriter(t, c, s, child)
	texts, err := c.readWorkflowInputs(ctx, child.TreeID, inputs)
	if err != nil || len(texts) != 1 || texts[0].Text != strings.Repeat("x", workflow.MaxPublicationBytes-3) {
		t.Fatalf("wrong seed: %v", err)
	}
	if got, err := c.readWorkflowInputs(ctx, child.TreeID, []workflow.Input{inputs[0], inputs[0]}); err != nil || len(got) != 2 || got[1] != texts[0] {
		t.Fatalf("rejected aggregate input within 256 KiB: %v", err)
	}
	if got, err := c.readWorkflowInputs(ctx, child.TreeID, []workflow.Input{inputs[0], inputs[0], inputs[0]}); got != nil || !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal("accepted oversized injection")
	}
	const original = "原文\n🌟"
	path := filepath.Join(s.workspace, "sub", "article")
	writeWorktreeFixture(t, path, original)
	final := `{"outputs":[` + artifactDoc + `"path":"sub/article"}]}`
	stale := child
	stale.Seq--
	if _, _, err := c.publishWorkflowResult(ctx, s, stale, final); err == nil {
		t.Fatal("stale result accepted")
	}
	out, review, err := c.publishWorkflowResult(ctx, s, child, final)
	if err != nil || review != "" || len(out) != 1 || out[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(original))) || out[0].Bytes != len(original) {
		t.Fatalf("invalid file publication: %v", err)
	}
	writeWorktreeFixture(t, path, "rewritten")
	r, err := s.workflow.End(4, child, workflow.NodeCompleted, out, review)
	if err != nil {
		t.Fatal(err)
	}
	a, err := r.NextAttempt("gate")
	if err != nil {
		t.Fatal(err)
	}
	reviewer := ParentRef{TreeID: child.TreeID, RunID: child.RunID, TaskID: session.NewID(), Seq: 5}
	s.workflow, err = r.Admit(5, r.Root, reviewer.TaskID, a)
	if err != nil {
		t.Fatal(err)
	}
	injected, err := c.readWorkflowInputs(ctx, child.TreeID, s.workflow.Nodes["gate"].Inputs)
	if err != nil || len(injected) != 1 || injected[0].Text != original || injected[0].Input != a.Inputs[0] {
		t.Fatalf("did not inject pinned file: %v", err)
	}
	wrong := a.Inputs[0]
	wrong.AttemptNo++
	if got, err := c.readWorkflowInputs(ctx, child.TreeID, []workflow.Input{wrong}); got != nil || !errors.Is(err, errStorage) {
		t.Fatal("crossed attempt boundary")
	}
	for _, reply := range []string{
		`approved`, `{"outputs":[]}`, `{"outputs":[],"review":"approved"}{}`, `{"outputs":[],"review":"approved","review":"changes_requested"}`,
		`{"outputs":[],"review":"changes_requested"}`,
		`{"outputs":[],"review":"changes_requested","report":"only a summary"}`,
		`{"outputs":[],"review":"changes_requested","review_feedback":""}`,
		`{"outputs":[],"review":"changes_requested","review_feedback":"   \t\n　"}`,
		`{"outputs":[],"review":"changes_requested","review_feedback":"\ud800"}`,
		`{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE\u0000"}`,
		`{"outputs":[],"review":"changes_requested","review_feedback":"` + strings.Repeat("x", session.MaxWorkflowFeedbackBytes+1) + `"}`,
		`{"outputs":[],"review":"approved","review_feedback":"PRIVATE"}`,
	} {
		if _, _, err := c.publishWorkflowResult(ctx, s, reviewer, reply); err == nil {
			t.Fatal("accepted missing or ambiguous review")
		}
	}
	for _, decision := range []string{workflow.Approved, workflow.ChangesRequested} {
		reply := `{"outputs":[],"review":"` + decision + `"}`
		if decision == workflow.ChangesRequested {
			reply = `{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE fix the missing section"}`
		}
		if _, got, err := c.publishWorkflowResult(ctx, s, reviewer, reply); err != nil || got != decision {
			t.Fatalf("lost structured review: %v", err)
		}
	}
	// A reviewer with exactly one text port must still decide explicitly.
	for i, n := range s.workflow.Graph.Nodes {
		if n.NodeID == "gate" {
			s.workflow.Graph.Nodes[i].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
		}
	}
	if _, _, err := c.publishWorkflowResult(ctx, s, reviewer, "approved"); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal("inferred a review from plain text")
	}
	if files, err := os.ReadDir(c.configDir); err != nil || len(files) != 0 {
		t.Fatal("ephemeral publication touched disk")
	}
}

func TestWorkflowArtifactReplyForms(t *testing.T) {
	const content = "实际结果\n} \"{quoted}\" \\"
	encoded, _ := json.Marshal(content)
	reply := `{"outputs":[` + artifactDoc + `"text":` + string(encoded) + `}]}`
	for name, final := range map[string]string{
		"fenced":                    "```json\r\n" + reply + "\r\n```",
		"bare fence":                "```\n" + reply + "\n```",
		"surrounding text":          "Completed. " + reply + "\nDone.",
		"plain":                     "  " + content + "\n",
		"null report":               strings.Replace(reply, `]}`, `],"report":null}`, 1),
		"number report":             strings.Replace(reply, `]}`, `],"report":42}`, 1),
		"optional fields":           strings.Replace(reply, `]}`, `],"report":{"summary":false}}`, 1),
		"invalid unicode in report": strings.Replace(reply, `]}`, `],"report":"\ud800"}`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			c, s, child := artifactFixture(t, false)
			artifactAdmitWriter(t, c, s, child)
			out, review, err := c.publishWorkflowResult(t.Context(), s, child, final)
			if err != nil || review != "" || len(out) != 1 || out[0].PortID != "doc" ||
				out[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(content))) {
				t.Fatalf("lost text or inferred a review: %+v %q %v", out, review, err)
			}
		})
	}
}

func TestWorkflowArtifactRejectsInvalidReplies(t *testing.T) {
	c, s, child := artifactFixture(t, true)
	artifactAdmitWriter(t, c, s, child)
	root := s.workspace
	writeWorktreeFixture(t, filepath.Join(c.configDir, "env"), "PRIVATE")
	writeWorktreeFixture(t, filepath.Join(root, ".git", "HEAD"), "PRIVATE")
	writeWorktreeFixture(t, filepath.Join(root, "sub", "text"), "PRIVATE")
	writeWorktreeFixture(t, filepath.Join(root, "bad"), "\xff")
	writeWorktreeFixture(t, filepath.Join(root, "large"), strings.Repeat("a", workflow.MaxPublicationBytes+1))
	linkDirectory(t, filepath.Join(root, "sub"), filepath.Join(root, "alias"))
	if err := os.Link(filepath.Join(c.configDir, "env"), filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	check := func(raw string, want error) {
		t.Helper()
		out, review, err := c.publishWorkflowResult(t.Context(), s, child, raw)
		if out != nil || review != "" || !errors.Is(err, want) || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), root) {
			t.Fatalf("expected safe rejection, got %v", err)
		}
	}
	valid := `{"outputs":[` + artifactDoc + `"text":"PRIVATE"}]}`
	for _, raw := range []string{
		" \n", "\xff", strings.Repeat("x", workflow.MaxPublicationBytes+1), "[" + valid + "]",
		"```json\n" + valid + valid + "\n```", "prefix " + `{"nested":` + valid + "}",
		valid + valid, "prefix " + valid + valid, `{"outputs":null}`, `{"review":"approved"}`, `{"outputs":[]}`,
		strings.Replace(valid, "outputs", "Outputs", 1), strings.Replace(valid, "draft", "other", 1),
		strings.Replace(valid, "PRIVATE", `\ud800`, 1), strings.Replace(valid, "PRIVATE", "\xff", 1),
		strings.Replace(valid, `"text":"PRIVATE"`, `"text":"PRIVATE","path":"sub/text"`, 1),
		strings.Replace(valid, `"text":"PRIVATE"`, `"text":"PRIVATE","text":"again"`, 1),
		strings.Replace(valid, `"text":"PRIVATE"`, `"text":null`, 1),
		strings.Replace(valid, `"text":"PRIVATE"`, `"PRIVATE":42`, 1),
		strings.Replace(valid, `]}`, `],"review":""}`, 1),
		strings.Replace(valid, `]}`, `],"report":null,"report":"again"}`, 1),
		strings.Replace(valid, `]}`, `],"summary":"unknown field"}`, 1),
	} {
		check(raw, workflow.ErrInvalid)
	}
	check(strings.Replace(valid, `"modality":"text"`, `"modality":"image"`, 1), driver.ModalityUnsupported)
	for _, name := range []string{"../PRIVATE", ".git/HEAD", "private-host/env", "sub", "alias/text", "hardlink", "large", "bad", filepath.Join(root, "sub", "text")} {
		encoded, _ := json.Marshal(name)
		check(`{"outputs":[`+artifactDoc+`"path":`+string(encoded)+`}]}`, workflow.ErrInvalid)
	}
}

func TestWorkflowArtifactRetainedWorkspace(t *testing.T) {
	c, s, child := artifactFixture(t, true)
	artifactAdmitWriter(t, c, s, child)
	key := worktreeKey(child.TreeID, child.TaskID)
	dir := worktreePath(c.configDir, key)
	writeWorktreeFixture(t, filepath.Join(s.workspace, "article"), "parent")
	writeWorktreeFixture(t, filepath.Join(dir, "article"), "isolated")
	_, id, err := directoryInfo(dir)
	if err != nil {
		t.Fatal(err)
	}
	node := s.nodes[child.TaskID]
	node.worktreeOwner, node.worktree.Key = child.TaskID, key
	node.retained = worktreeAllocationRecord{Key: key, AdmissionSeq: child.Seq, DirectoryID: id}
	s.nodes[child.TaskID] = node
	final := `{"outputs":[` + artifactDoc + `"path":"article"}]}`
	out, _, err := c.publishWorkflowResult(t.Context(), s, child, final)
	if err != nil || len(out) != 1 || out[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("isolated"))) {
		t.Fatalf("wrong producer workspace: %v", err)
	}
	node.retained.DirectoryID = s.workspaceID
	s.nodes[child.TaskID] = node
	if _, _, err := c.publishWorkflowResult(t.Context(), s, child, final); err == nil {
		t.Fatal("accepted changed worktree identity")
	}
}

func TestWorkflowArtifactRootWorktree(t *testing.T) {
	ctx := t.Context()
	c, s, child := artifactFixture(t, true)
	ep, err := endpoint.Resolve(c.configDir)
	if err != nil {
		t.Fatal(err)
	}
	c.endpoint, c.configDir = ep, ep.ConfigDir()
	c.cutoff = &shutdownCutoff{core: c, done: make(chan struct{})}
	c.worktreeTests.systemDirectories = worktreeTestDirectories
	m := createRootWorktree(t, c, rootWorktreeRequest(t, c))
	s.workspace, s.workspaceID = m.Directory, m.DirectoryID
	const article = "planet output"
	writeWorktreeFixture(t, filepath.Join(m.Directory, "sub", "article"), article)
	seed := json.RawMessage(`[` + artifactDoc + `"path":"file"},{"port_id":"meta","type_id":"draft","modality":"text","text":"meta"}]`)
	r := s.workflow
	out, err := c.publishWorkflowSeed(ctx, s, r.Root, seed)
	if err != nil || len(out) != 2 {
		t.Fatalf("star file seed: %+v, %v", out, err)
	}
	r, err = r.Seed(2, r.Root, out)
	if err != nil {
		t.Fatal(err)
	}
	a, err := r.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	s.workflow, err = r.Admit(child.Seq, r.Root, child.TaskID, a)
	if err != nil {
		t.Fatal(err)
	}
	reply := func(path string) string {
		return `{"outputs":[` + artifactDoc + `"path":` + fmt.Sprintf("%q", path) + `}]}`
	}
	out, _, err = c.publishWorkflowResult(ctx, s, child, reply("sub/article"))
	if err != nil || len(out) != 1 || out[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(article))) {
		t.Fatalf("planet file result: %+v, %v", out, err)
	}
	deny := func(name string) {
		t.Helper()
		if _, _, err := c.publishWorkflowResult(ctx, s, child, reply(name)); !errors.Is(err, workflow.ErrInvalid) {
			t.Fatalf("accepted unauthorized artifact %s: %v", name, err)
		}
	}
	config := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(m.Directory))))
	writeWorktreeFixture(t, filepath.Join(config, "env"), "secret")
	writeWorktreeFixture(t, filepath.Join(config, "agent.json"), "secret")
	linkDirectory(t, config, filepath.Join(m.Directory, "outside"))
	for _, name := range []string{"../../../../env", ".git", "outside/agent.json", filepath.Join(config, "env")} {
		deny(name)
	}
	for _, dir := range []string{config, filepath.Join(config, "platform", "v2", "trees"), filepath.Join(filepath.Dir(m.Directory), "root-"+session.NewID())} {
		writeWorktreeFixture(t, filepath.Join(dir, "private"), "secret")
		s.workspace, _, s.workspaceID, err = gitDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		deny("private")
	}
	s.workspace, s.workspaceID = m.Directory, m.ProjectID
	deny("sub/article")
	s.workspaceID = m.DirectoryID
	if err := os.Rename(m.RegistrationDir, m.RegistrationDir+".moved"); err != nil {
		t.Fatal(err)
	}
	deny("sub/article")
}
