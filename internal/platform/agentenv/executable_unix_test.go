//go:build !windows

package agentenv

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareValidatesUnixScriptInterpreter(t *testing.T) {
	f := newFixture(t)
	script := filepath.Join(f.install, "launcher")
	workspaceNode := filepath.Join(f.workspace, "node")
	installedNode := filepath.Join(f.install, "node")
	copyProbe(t, workspaceNode)
	copyProbe(t, installedNode)
	installedNu := filepath.Join(f.install, "nu")
	copyProbe(t, installedNu)
	linked := filepath.Join(f.base, "linked-bin")
	mkdirFixture(t, linked)
	linkTestFile(t, workspaceNode, filepath.Join(linked, "node"))
	repo := filepath.Join(f.base, "repo")
	mkdirFixture(t, filepath.Join(repo, ".git"))
	gitNode := filepath.Join(repo, "node")
	copyProbe(t, gitNode)
	snapshot := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"codex","executable":%q}`, script))
	a := instance(t, snapshot, "codex", "alpha")
	for _, test := range []struct {
		name, shebang string
		path          []string
		reject        bool
	}{
		{"workspace interpreter", workspaceNode, []string{f.install}, true},
		{"Git interpreter", gitNode, []string{f.install}, true},
		{"first PATH interpreter points into workspace", "/usr/bin/env node", []string{linked, f.install}, true},
		{"complex env flags", "/usr/bin/env -S node --flag", []string{f.install}, true},
		{"nushell env wrapper", "/usr/bin/env nu", []string{f.install}, true},
		{"verified direct interpreter", installedNode, []string{f.install}, false},
		{"verified PATH interpreter", "/usr/bin/env node", []string{f.workspace, f.install}, false},
		{"verified env split interpreter", "/usr/bin/env -S node", []string{f.install}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			useStartupPATH(t, test.path...)
			writeExecutableFixture(t, script, "#!"+test.shebang+"\n")
			if test.reject {
				requireRejectedLaunch(t, a, f.config, f.workspace, false, "executable_unsafe")
				return
			}
			launch, err := Prepare(a, f.config, f.workspace, false)
			if err != nil || launch.Path != script || mapEnvironment(t, launch.Env)["PATH"] != f.install {
				t.Fatalf("expected the script with a verified interpreter and PATH: %v", err)
			}
		})
	}
}

func TestPrepareVerifiesEnvInterpreterOnFinalPATH(t *testing.T) {
	f := newFixture(t)
	discarded := filepath.Join(f.base, "rejected-bin")
	linked := filepath.Join(f.base, "linked-bin")
	mkdirFixture(t, discarded)
	mkdirFixture(t, linked)
	writeExecutableFixture(t, filepath.Join(discarded, "codex"), "invalid entry")
	copyProbe(t, filepath.Join(discarded, "node"))
	workspaceNode := filepath.Join(f.workspace, "node")
	copyProbe(t, workspaceNode)
	linkTestFile(t, workspaceNode, filepath.Join(linked, "node"))
	writeExecutableFixture(t, filepath.Join(f.install, "codex"), "#!/usr/bin/env node\n")
	useStartupPATH(t, discarded, linked, f.install)
	snapshot := f.snapshot(t, `"alpha":{"driver":"codex","executable":"codex"}`)
	a := instance(t, snapshot, "codex", "alpha")
	requireRejectedLaunch(t, a, f.config, f.workspace, false, "executable_unsafe")
	requireAbsent(t, f.auth("codex", "alpha"))
}

func TestPrepareRejectsUnrecognizedUnixExecutableFormats(t *testing.T) {
	f := newFixture(t)
	rejected := filepath.Join(f.base, "rejected-bin")
	mkdirFixture(t, rejected)
	useStartupPATH(t, rejected, f.install)
	invalid := filepath.Join(rejected, "codex")
	snapshot := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"codex","executable":"codex"},"explicit":{"driver":"codex","executable":%q}`, invalid))
	bare := instance(t, snapshot, "codex", "alpha")
	explicit := instance(t, snapshot, "codex", "explicit")
	for _, test := range []struct{ name, contents string }{
		{"empty", ""},
		{"plain text", "not an executable\n"},
		{"truncated elf magic", "\x7fELF"},
		{"truncated macho magic", "\xfe\xed\xfa\xcf"},
	} {
		t.Run(test.name, func(t *testing.T) {
			writeExecutableFixture(t, invalid, test.contents)
			requireRejectedLaunch(t, explicit, f.config, f.workspace, false, "executable_unsafe")
			launch, err := Prepare(bare, f.config, f.workspace, false)
			if err != nil || launch.Path != filepath.Join(f.install, "codex") || mapEnvironment(t, launch.Env)["PATH"] != f.install {
				t.Fatalf("expected the next verified installation and a PATH without the rejected candidate: %v", err)
			}
		})
	}
}

func writeExecutableFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareKimiCodeRequiresNativeUnixExecutable(t *testing.T) {
	f, interpreter := newKimiFixture(t)
	program := filepath.Join(f.install, "script")
	writeExecutableFixture(t, program, "#!"+interpreter+"\n")
	setKimiFixtureDigest(t, program)
	a, _ := kimiInstances(t, f, program)
	requireRejectedLaunch(t, a, f.config, f.workspace, false, "executable_unsafe")
	requireAbsent(t, filepath.Join(f.config, "platform"))
}
