package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func mustPermissionRules(t *testing.T, raw PermissionRules) *ParsedPermissionRules {
	t.Helper()
	p, err := ParsePermissionRules(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPermissionFullShellScopedRestrictions(t *testing.T) {
	r := New()
	ran := 0
	shell := r.tools["shell"]
	shell.Handler = func(context.Context, Env, json.RawMessage) (any, error) {
		ran++
		return "ok", nil
	}
	r.tools["shell"] = shell
	for _, action := range []permissionDecision{deny, ask} {
		rules := PermissionRules{Ask: []string{"Shell(git status *)", "Shell(awk *)"}, Allow: []string{"Shell"}}
		want := error(driver.ApprovalUnavailable)
		if action == deny {
			rules.Deny = []string{"Shell(git status *)", "Shell(awk *)"}
			want = os.ErrPermission
		}
		env := Env{PermissionTier: driver.TierFull, PermissionRules: mustPermissionRules(t, rules)}
		execute := func(command string) error {
			raw, _ := json.Marshal(map[string]string{"command": command})
			_, err := r.Execute(t.Context(), env, "shell", raw)
			return err
		}
		for _, command := range []string{
			"if ($true) { git status --short }", "if true; then git status --short; fi",
			"{ git status --short; }", "(git status --short)", "pwd && git\tstatus --short",
			"git 'status' --short", "g\"it\" status --short", "echo $(git status --short)",
			"command git status --short", "env MODE=test git status --short", "sh -c 'git status --short'",
			"return git status --short", "find . -exec git status --short ';'", `awk 'BEGIN {system("git status --short")}'`,
			"$out = git status --short", "$a=$b=git status --short", "[string]$result = git status --short",
			"$result = & git status --short", "$out = \"$(git status --short)\"",
		} {
			before := ran
			if err := execute(command); !errors.Is(err, want) || ran != before {
				t.Errorf("%s bypassed by %q: %v, executions=%d", action, command, err, ran-before)
			}
		}
		for _, command := range []string{
			"pwd", "git diff --stat", "pwd && ls", "find . -name '*.go'", "echo 'ok; git status --short'", "echo \"ok | git status --short\"",
			"& $program status", "Invoke-Expression $command", "eval \"$command\"", "pwsh -Command $script",
			"if true; then pwd; fi", "exec other-command", "pwd | xargs unknown", "$out = 'git status --short'", "$out = git diff --stat",
		} {
			before := ran
			if err := execute(command); err != nil || ran != before+1 {
				t.Errorf("%s blocked unrelated command %q: %v", action, command, err)
			}
		}
	}
}

func TestPermissionRecursiveSearchPrunesRestrictedEntries(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"private/deep/secret.txt": "match private-sentinel",
		"private/.gitignore":      "\x00",
		"review/secret.txt":       "match review-sentinel",
		"public/secret.txt":       "match secret-sentinel",
		"public/ask.txt":          "match ask-sentinel",
		"public/visible.txt":      "match public",
		"public/.gitignore":       "visible.txt\n",
	} {
		writeSearchFixture(t, root, name, text)
	}
	r := New()
	for tool, pattern := range map[string]string{"grep": "match", "glob": "**/*.txt"} {
		t.Run(tool, func(t *testing.T) {
			rules := PermissionRules{
				Deny:  []string{tool + "(./private/**)", tool + "(./public/secret.txt)", tool + "(.gitignore)"},
				Ask:   []string{tool + "(./review/**)", tool + "(ask.txt)"},
				Allow: []string{tool},
			}
			env := Env{Workspace: root, PermissionTier: driver.TierFull, PermissionRules: mustPermissionRules(t, rules)}
			execute := func(path string) (searchReport, error) {
				raw, _ := json.Marshal(map[string]string{"pattern": pattern, "path": path})
				out, err := r.Execute(t.Context(), env, tool, raw)
				if err != nil {
					return searchReport{}, err
				}
				var report searchReport
				err = json.Unmarshal([]byte(out.Text), &report)
				return report, err
			}
			for _, path := range []string{".", "public", filepath.Join(root, "public")} {
				got, err := execute(path)
				if err != nil || got.ScannedFiles != 1 || got.IgnoreErrors != 0 || len(got.Matches) != 1 || !strings.Contains(got.Matches[0], "visible.txt") {
					t.Fatalf("search %q leaked a restricted entry or read restricted ignore rules: %+v, %v", path, got, err)
				}
			}
			for _, path := range []string{"private", "private/deep", "private/../public"} {
				if _, err := execute(path); !errors.Is(err, os.ErrPermission) {
					t.Fatalf("entered denied directory %s: %v", path, err)
				}
			}
			if _, err := execute("review"); !errors.Is(err, driver.ApprovalUnavailable) {
				t.Fatal("unapproved explicit search", err)
			}
			approvals := 0
			env.Approve = func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error) {
				approvals++
				return driver.Allow, nil
			}
			got, err := execute("review")
			if err != nil || approvals != 1 || got.ScannedFiles != 1 || len(got.Matches) != 1 {
				t.Fatalf("approved search: %+v, %v, approvals=%d", got, err, approvals)
			}
			rules.Ask = append(rules.Ask, tool)
			env.PermissionRules = mustPermissionRules(t, rules)
			got, err = execute(".")
			if err != nil || approvals != 2 || got.ScannedFiles != 1 || len(got.Matches) != 1 || !strings.Contains(got.Matches[0], "visible.txt") {
				t.Fatalf("broad approval covered a nested restriction: %+v, %v, approvals=%d", got, err, approvals)
			}
		})
	}
}

func TestPermissionRulesRejectInvalidConfiguration(t *testing.T) {
	for _, bad := range []string{"", "(*)", "unregistered", "read(", "read)", "read()", "read( )", "read([bad)",
		"read([z-a])", "read(./a/**b)", "edit(../*)", "shell(git *)junk", "shell([)", "mcp(/tool)",
		"mcp(server:)", "mcp(server/tool/more)", "task(*)", "read(x)\nwrite"} {
		p, err := ParsePermissionRules(PermissionRules{Allow: []string{"read", bad}})
		if p != nil || err == nil || !strings.Contains(err.Error(), "permissions.allow[1]") {
			t.Errorf("accepted or misreported %q: %v", bad, err)
		}
	}
	raw := PermissionRules{Deny: []string{"Shell", "read", "read"}, Allow: []string{"mcp(db:info)"}}
	original := mustPermissionRules(t, raw)
	raw.Deny[0] = "write"
	equivalent := mustPermissionRules(t, PermissionRules{Deny: []string{"READ", "shell"}, Allow: []string{"mcp(db/info)"}})
	got := original.Summary()
	if len(got.SHA256) != 64 || !got.Restricted || got.DeniedTools != "read,shell" || got != equivalent.Summary() ||
		got.SHA256 == mustPermissionRules(t, raw).Summary().SHA256 {
		t.Fatalf("unstable permission digest: %+v", got)
	}
	other := mustPermissionRules(t, PermissionRules{Ask: []string{"shell", "read"}, Allow: []string{"mcp(db:info)"}})
	if summary := other.Summary(); !summary.Restricted || summary.DeniedTools != "" || summary.SHA256 == got.SHA256 {
		t.Fatalf("lost action or reported an unenforceable mapping: %+v", summary)
	}
}

func TestPermissionRulePrecedenceAndTargets(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	makeFileDirectoryAlias(t, outside, filepath.Join(workspace, "escape"))
	if err := os.Mkdir(filepath.Join(workspace, "private"), 0700); err != nil {
		t.Fatal(err)
	}
	makeFileDirectoryAlias(t, filepath.Join(workspace, "private"), filepath.Join(workspace, "alias"))
	p := mustPermissionRules(t, PermissionRules{
		Deny:  []string{"READ(.env*)", "Read(private/**)", "write(./src/*)", "Shell(git push *)", "mcp(db:delete)"},
		Ask:   []string{"read", "edit(./**)", "grep(./private/**)", "glob(./src/*)", "shell(git *)", "mcp(db/*)"},
		Allow: []string{"read", "edit", "write(./**)", "shell(git *)", "mcp(db/delete)", "mcp(other:status)"},
	})
	paths := func(path string) string { return fmt.Sprintf(`{"path":%q}`, path) }
	for _, tc := range []struct {
		name, args string
		work, full permissionDecision
	}{
		{"read", paths(".env"), deny, deny},
		{"read", paths("./tmp/../.env.local"), deny, deny},
		{"read", paths(filepath.Join(workspace, "a", ".env.prod")), deny, deny},
		{"read", paths("alias/secret"), deny, deny},
		{"read", paths("normal"), ask, ask},
		{"write", paths("src/file.go"), deny, deny},
		{"write", paths("src/sub/file.go"), allow, allow},
		{"write", paths("../other/new"), ask, allow},
		{"write", paths(filepath.Join(outside, "new")), ask, allow},
		{"write", paths("escape/missing/new"), ask, allow},
		{"edit", paths("src/sub/file.go"), ask, ask},
		{"glob", paths("src/x"), ask, ask},
		{"grep", paths("private/sub/x"), ask, ask},
		{"shell", `{"command":"git push"}`, deny, deny},
		{"shell", `{"command":"git push origin foo/bar"}`, deny, deny},
		{"shell", `{"command":"pwd && git  push origin main"}`, deny, deny},
		{"shell", `{"command":"git push origin; pwd"}`, deny, deny},
		{"shell", `{"command":"ls | git push origin"}`, deny, deny},
		{"shell", `{"command":"git status"}`, ask, ask},
		{"shell", `{"command":"pwd"}`, allow, allow},
		{"shell", `{"command":"pwd && ls"}`, ask, allow},
		{"shell", `{"command":"rm -rf tmp"}`, ask, allow},
		{"shell", `{"command":"unknown-tool"}`, ask, allow},
		{"mcp_db", `{"tool":"delete"}`, deny, deny},
		{"mcp_db", `{"tool":"status"}`, ask, ask},
		{"mcp_db", `{"tool":"nested/name"}`, ask, ask},
		{"mcp_db", `{}`, ask, ask},
		{"mcp_other", `{"tool":"status"}`, allow, allow},
		{"mcp_other", `{"tool":"Status"}`, ask, allow},
		{"mcp_other", `{"tool":"write"}`, ask, allow},
		{"mcp_other", `{}`, allow, allow},
		{"unknown", `{}`, ask, allow},
	} {
		target, err := (Tool{Name: tc.name}).permissionTarget(Env{Workspace: workspace, PermissionRules: p}, []byte(tc.args))
		if err != nil {
			t.Errorf("%s %s: %v", tc.name, tc.args, err)
			continue
		}
		for tier, want := range map[driver.PermissionTier]permissionDecision{driver.TierWork: tc.work, driver.TierFull: tc.full} {
			if got := p.decide(tier, target); got != want {
				t.Errorf("%s %s %s => %s, want %s", tier, tc.name, tc.args, got, want)
			}
		}
	}
}

func TestPermissionFileAliasesAndScopedAllow(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(root, ".env")
	writeFileFixture(t, secret, "secret")
	if runtime.GOOS == "windows" {
		p := mustPermissionRules(t, PermissionRules{Deny: []string{"read(./.env)"}})
		env := Env{Workspace: root, PermissionRules: p, PermissionTier: driver.TierFull}
		args, _ := json.Marshal(map[string]string{"path": `\\?\` + secret})
		if _, err := New().Execute(t.Context(), env, "read", args); !errors.Is(err, os.ErrPermission) {
			t.Fatal("Win32 extended path bypassed anchored rule", err)
		}
	}
	alias := filepath.Join(root, "public")
	if err := os.Symlink(secret, alias); err != nil {
		t.Skipf("file symlinks unavailable: %v", err)
	}
	r := New()
	p := mustPermissionRules(t, PermissionRules{Deny: []string{"read(.env*)"}, Allow: []string{"read(./**)", "write(./**)"}})
	env := Env{Workspace: root, PermissionRules: p, PermissionTier: driver.TierFull}
	if result, err := r.Execute(t.Context(), env, "read", []byte(`{"path":"public"}`)); !errors.Is(err, os.ErrPermission) || result.Text != "" {
		t.Fatalf("leaf alias exposed protected file: %v", err)
	}
	env.PermissionTier = driver.TierWork
	outside := t.TempDir()
	makeFileDirectoryAlias(t, outside, filepath.Join(root, "escape"))
	for _, name := range []string{"escape/new.txt", filepath.Join(outside, "new.txt")} {
		if _, err := r.Execute(t.Context(), env, "write", []byte(fileMutationArgs("write", name, "", "bad"))); !errors.Is(err, driver.ApprovalUnavailable) {
			t.Fatalf("scoped allow escaped via %q: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved write ran", err)
	}
}

func TestPermissionApprovalOnlyOnceAndNeverOnFailure(t *testing.T) {
	for _, outcome := range []string{"nil", "deny", "invalid", "disconnect", "cancel", "allow"} {
		t.Run(outcome, func(t *testing.T) {
			r := New()
			approvals, calls := 0, 0
			tool := r.tools["shell"]
			tool.Handler = func(context.Context, Env, json.RawMessage) (any, error) {
				calls++
				return "ok", nil
			}
			r.tools["shell"] = tool
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			env := Env{PermissionRules: mustPermissionRules(t, PermissionRules{Ask: []string{"Shell(git push *)"}})}
			if outcome != "nil" {
				env.Approve = func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					approvals++
					if req.Effects != driver.Shell || !strings.Contains(req.Summary, "git push origin main") {
						t.Fatalf("incorrect approval %+v", req)
					}
					switch outcome {
					case "cancel":
						cancel()
					case "deny":
						return driver.Deny, nil
					case "invalid":
						return "allow_always", nil
					case "disconnect":
						return driver.Allow, errors.New("client disconnected")
					}
					return driver.Allow, nil
				}
			}
			if _, err := r.Execute(ctx, env, "shell", []byte(`{}`)); err == nil || approvals != 0 || calls != 0 {
				t.Fatal("invalid arguments reached approval or execution")
			}
			for i := 1; i <= 2; i++ {
				_, err := r.Execute(ctx, env, "shell", []byte(`{"command":"git push origin main"}`))
				if outcome == "allow" {
					if err != nil || calls != i || approvals != i {
						t.Fatalf("call %d: %v, calls=%d approvals=%d", i, err, calls, approvals)
					}
				} else if err == nil || calls != 0 || outcome == "nil" && !errors.Is(err, driver.ApprovalUnavailable) {
					t.Fatalf("failure allowed execution: %v, calls=%d", err, calls)
				}
			}
		})
	}
}

func TestPermissionHardLimitsBeforeRules(t *testing.T) {
	r := New()
	ran := false
	r.Register(Tool{Name: "mcp_demo", Schema: Schema(`{"tool":{"type":"string"}}`), Effects: driver.MCP,
		Handler: func(context.Context, Env, json.RawMessage) (any, error) { ran = true; return "bad", nil }})
	root := t.TempDir()
	worktree, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	for _, env := range []Env{
		{PermissionTier: driver.TierPlan},
		{ReadOnly: true, PermissionTier: driver.TierFull},
		{Permission: new(driver.FileWrite), PermissionTier: driver.TierFull},
		{Worktree: worktree, PermissionTier: driver.TierFull},
		{MCPAllowed: func(string, string) bool { return false }, PermissionTier: driver.TierFull},
	} {
		env.PermissionRules = mustPermissionRules(t, PermissionRules{Ask: []string{"mcp(demo)"}, Allow: []string{"mcp"}})
		env.Approve = func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error) {
			t.Fatal("hard denial must precede approval")
			return driver.Allow, nil
		}
		if _, err := r.Execute(t.Context(), env, "mcp_demo", []byte(`{"tool":"write"}`)); err == nil || ran {
			t.Fatal("MCP bypassed a hard limit")
		}
	}
	env := Env{Workspace: root, PermissionTier: driver.TierPlan, PermissionRules: mustPermissionRules(t, PermissionRules{Allow: []string{"write", "shell"}})}
	for _, name := range []string{"write", "shell"} {
		for _, def := range r.Definitions(env) {
			if def.Name == name {
				t.Fatalf("Plan exposed %s", name)
			}
		}
	}
	if _, err := r.Execute(t.Context(), env, "write", []byte(`{"path":"new","content":"bad"}`)); err == nil {
		t.Fatal("Plan allowed a write")
	}
}
