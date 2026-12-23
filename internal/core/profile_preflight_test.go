package core

import (
	"context"
	"maps"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func preflightClient(t *testing.T, conn net.Conn) *coreclient.Client {
	t.Helper()
	client, err := coreclient.Open(t.Context(), conn, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func requirePreflight(t *testing.T, client *coreclient.Client, p localipc.ProfilePreflightParams, state, reason string) localipc.ProfilePreflightResult {
	t.Helper()
	got, err := client.ProfilePreflight(t.Context(), p)
	if err != nil || got.Ref != p.Ref || got.State != state || got.Reason != reason ||
		got.Selection != nil && got.Selection.BackendRef != "" {
		t.Fatalf("preflight want %s/%s, got %+v, %v", state, reason, got, err)
	}
	return got
}

func TestProfilePreflightIPC(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			const initial = `{"model":"test/vendor/first","provider":{"test":{"options":{"baseURL":"https://example.invalid"}}}}`
			writeSelectionConfig(t, config, initial)
			star := treeProfileTemplate(agentprofile.Star, "private root")
			global := writeChildProfile(t, config, driver.GlobalScope, star)
			star.PermissionCeiling = []string{}
			ref := writeChildProfile(t, filepath.Join(dir, ".starscode"), driver.ProjectScope, star)
			home, work := indexFiles(t, config), indexFiles(t, dir)
			calls := make(chan agent.RunOptions, 1)
			factory := func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
				return profileRootEngine{&testEngine{dir: path, store: session.NewMemory()}, calls}, nil
			}
			var c *Core
			var conn net.Conn
			if mode == "ephemeral" {
				var err error
				c, conn, err = StartEphemeral(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close() })
				c.factory = factory
			} else {
				l := newTestListener()
				c = startTestCore(t, config, l, nil, factory)
				old := versionedPeer(t, l, localipc.GroupCore)
				if slices.Contains(old.Negotiated().Capabilities, localipc.GroupProfiles) {
					t.Fatal("core-only client received profile use")
				}
				server, peer := net.Pipe()
				l.incoming <- server
				conn = peer
			}
			client := preflightClient(t, conn)
			q := localipc.ProfilePreflightParams{Workspace: dir, Ref: global}
			_, err := client.ProfilePreflight(t.Context(), q)
			requireIndexError(t, err, "profile_conflict")
			q.Ref = ref
			preview := requirePreflight(t, client, q, "allowed", "supported")
			if preview.Budget != nil || preview.Basis != "prospective" || preview.Selection.Model != "test/vendor/first" || preview.PermissionCeiling != 0 ||
				preview.Selection.Mode != "plan" || c.snapshot != nil || c.runtimeRevision != "" || c.slotLimit != 0 ||
				len(c.workspaces) != 0 || len(c.trees) != 0 || len(calls) != 0 {
				t.Fatalf("unexpected preview or runtime initialization: %+v", preview)
			}
			if _, err := c.frozenProfiles.Read(ref); err == nil {
				t.Fatal("preflight froze the template")
			}
			writeCoreConfig(t, config, "https://example.invalid")
			run, _, err := client.StartTurn(t.Context(), localipc.StartTurnParams{Workspace: dir, Input: "start", ProfileRef: &ref})
			if err != nil {
				t.Fatal(err)
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)
			selected := *(<-calls).Selection
			selected.BackendRef = ""
			q.IncludeBudget = true
			running := requirePreflight(t, client, q, "allowed", "supported")
			if running.Budget == nil || running.Budget.MaxTokens != 65536 || running.Basis != "running" || running.Selection.Model != "test/model" || *running.Selection != handoffSelection(selected) {
				t.Fatalf("preview diverged from the running binding: %+v", running)
			}
			writeSelectionConfig(t, config, initial)
			next := requirePreflight(t, client, q, "allowed", "supported")
			if next.Basis != "prospective" || *next.Selection != *preview.Selection || c.snapshot.Main != selected.Model {
				t.Fatalf("preflight did not preview the saved configuration independently: %+v", next)
			}
			if mode == "ephemeral" {
				if err := c.Close(); err != nil || !maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir)) {
					t.Fatalf("ephemeral profile use changed storage: %v", err)
				}
			}
		})
	}
}

func preflightCaller(ref ParentRef) *localipc.ProfilePreflightParent {
	return &localipc.ProfilePreflightParent{TreeID: ref.TreeID, RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq}
}

func TestProfilePreflightAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	c, l, calls := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	server, peer := net.Pipe()
	l.incoming <- server
	client := preflightClient(t, peer)
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	head := taskTreeView(t, c, run.TreeID).Seq
	for _, tc := range []struct {
		backend, model string
		mode           driver.Mode
		want           driver.SelectionError
	}{
		{"codex", "codex/chat", driver.Plan, driver.StrictPlanUnsupported},
		{"claude", "claude/chat", driver.Plan, driver.StrictPlanUnsupported},
		{"acp", acpTestModel, driver.Agent, driver.PermissionUnsupported},
		{driver.NativeID, "test/model", driver.Agent, driver.ModalityUnsupported},
	} {
		p := treeProfileTemplate(agentprofile.Star, "private instructions")
		p.Binding, p.Mode = agentprofile.Binding{Driver: tc.backend, Model: tc.model}, tc.mode
		if tc.backend == driver.NativeID {
			p.InputModalities = []string{agentprofile.Image}
		}
		q := localipc.ProfilePreflightParams{Workspace: dir, Ref: writeChildProfile(t, config, driver.GlobalScope, p)}
		want := tc.want
		if tc.backend == "acp" {
			requirePreflight(t, client, q, "allowed", "supported")
		} else {
			requirePreflight(t, client, q, "blocked", string(tc.want))
			_, _, err := client.StartTurn(t.Context(), localipc.StartTurnParams{Workspace: dir, Input: "blocked", ProfileRef: &q.Ref})
			requireIndexError(t, err, string(tc.want))
		}
		p.Kind = agentprofile.Planet
		q.Ref = writeChildProfile(t, config, driver.GlobalScope, p)
		requirePreflight(t, client, q, "blocked", string(want))
		q.Parent = preflightCaller(root.tasks.Parent)
		requirePreflight(t, client, q, "blocked", string(want))
		_, err := c.AdmitChild(root.tasks.Parent, NodeSpec{ProfileRef: &q.Ref})
		taskFailure(t, err, want)
	}
	if taskTreeView(t, c, run.TreeID).Seq != head || len(calls) != 0 {
		t.Fatal("blocked requests advanced the tree or started a backend")
	}
	requireNoACPCoreDir(t, config, "auth")
	requireNoACPCoreDir(t, config, "profile-snapshots")
}

func TestProfilePreflightParentAndCheckout(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(3, 8, 0))
	c, l, calls := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	c.worktreeTests = worktreeTestHooks{systemDirectories: worktreeTestDirectories, command: func(*exec.Cmd) { t.Error("preflight invoked Git") }}
	server, peer := net.Pipe()
	l.incoming <- server
	client := preflightClient(t, peer)
	p := treeProfileTemplate(agentprofile.Planet, "private child")
	q := localipc.ProfilePreflightParams{Workspace: dir, Ref: writeChildProfile(t, config, driver.GlobalScope, p)}
	requirePreflight(t, client, q, "conditional", "parent_required")
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	q.Parent = preflightCaller(root.tasks.Parent)
	head := taskTreeView(t, c, run.TreeID).Seq
	stale := *q.Parent
	stale.AdmissionSeq++
	for _, bad := range []localipc.ProfilePreflightParams{
		{Workspace: t.TempDir(), Ref: q.Ref, Parent: q.Parent},
		{Workspace: dir, Ref: q.Ref, Parent: &stale},
	} {
		_, err := client.ProfilePreflight(t.Context(), bad)
		requireIndexError(t, err, string(driver.TaskParentMismatch))
	}
	p.ProfileID, p.Worktree = "isolated", agentprofile.Isolated
	isolated := q
	isolated.Ref = writeChildProfile(t, config, driver.GlobalScope, p)
	got := requirePreflight(t, client, isolated, "conditional", "worktree_checkout_required")
	if got.Selection.Permission != uint8(driver.FileWrite|driver.Task) || taskTreeView(t, c, run.TreeID).Seq != head {
		t.Fatal("checkout preview retained forbidden effects or changed the tree")
	}
	requireNoACPCoreDir(t, config, "worktrees")
	child, stop := startHostedCall(t, root.ctx, root.tasks, taskSpec(driver.NativeID, driver.Plan))
	defer stop()
	_, err := client.ProfilePreflight(t.Context(), q) // root yielded its slot
	requireIndexError(t, err, string(driver.TaskParentMismatch))
	q.Parent = preflightCaller(child.node.ParentRef)
	got = requirePreflight(t, client, q, "allowed", "supported")
	if got.Selection.Mode != "plan" || got.Selection.Permission != uint8(driver.Task) || got.PermissionCeiling != driver.AllEffects {
		t.Fatalf("read-only parent widened permissions: %+v", got)
	}
	// Supply a retained directory identity without performing a Git checkout.
	key := worktreeKey(run.TreeID, child.node.TaskID)
	path := worktreePath(c.configDir, key)
	writeCoreRule(t, path, ".starscode/AGENTS.md", "<!-- starscode:end -->")
	_, id, err := directoryInfo(path)
	if err != nil {
		t.Fatal(err)
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	original := tree.state.nodes[child.node.TaskID]
	node := original
	node.worktreeOwner, node.worktree.Key, node.retained.DirectoryID = child.node.TaskID, key, id
	tree.state.nodes[child.node.TaskID] = node
	tree.mu.Unlock()
	defer func() {
		tree.mu.Lock()
		tree.state.nodes[child.node.TaskID] = original
		tree.mu.Unlock()
	}()
	requirePreflight(t, client, q, "blocked", "rules_error")
	writeCoreRule(t, path, ".starscode/AGENTS.md", "checkout rules")
	requirePreflight(t, client, q, "allowed", "supported")
	isolated.Parent = q.Parent
	requirePreflight(t, client, isolated, "blocked", string(driver.WorktreeNested))
	_, err = c.AdmitChild(child.node.ParentRef, NodeSpec{ProfileRef: &isolated.Ref})
	taskFailure(t, err, driver.WorktreeNested)
}
