package providerconfig

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func modelDocument(t *testing.T, config, workspace string, scope driver.Scope, model string) ModelRule {
	t.Helper()
	r, err := ReadModelRule(config, workspace, "catalog", scope, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestModelRuleSharedAliasPreviewMatchesNextInvocation(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	const model = "router/vendor/Chat"
	const other = "router/vendor/chat"
	const original = "\ufefforiginal\r\n"
	writeRuleFixture(t, config, ruleIndexFile, `{"provider":{"router":"rule-common"},"model":{"router/vendor/Chat":"rule-common","router/vendor/chat":"rule-common"},"role":{"reviewer":"rule-common"}}`)
	writeRuleFixture(t, config, "agents/rule-common/AGENTS.md", original)
	writeRuleFixture(t, config, AgentsFilename, strings.Repeat("界", driver.MaxRuleRunes))
	writeRuleFixture(t, workspace, ".starscode/AGENTS.md", namedRule("style", "project"))
	ref := ruleProfileRef(driver.GlobalScope)
	selected := driver.Selection{Driver: driver.NativeID, Provider: "router", Model: model, Role: "reviewer"}
	rule := modelDocument(t, config, workspace, driver.GlobalScope, model)
	if !rule.Mapped() || !rule.Shared() || rule.Text() != "original\r\n" {
		t.Fatal("wrong physical target")
	}
	prompt := "profile\n" + namedRule("style", "template")
	text := "new body\n" + namedRule("style", "global")
	change, err := rule.Prepare("", text, selected, &ref, prompt, nil)
	if err != nil {
		t.Fatal(err)
	}
	summary := change.Summary()
	if !summary.Truncated || len(summary.Overrides) != 2 || summary.Overrides[0].From != driver.GlobalModelRules ||
		summary.Overrides[0].To != driver.ProfileRules || summary.Overrides[1].To != driver.ProjectRules {
		t.Fatalf("summary = %+v", summary)
	}
	if _, err := os.Stat(filepath.Join(config, "agents", change.alias)); !os.IsNotExist(err) {
		t.Fatal("preview wrote a body")
	}
	version, err := change.Publish(nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded := modelDocument(t, config, workspace, driver.GlobalScope, model)
	if loaded.Revision() != version || loaded.Shared() || loaded.Text() != text || loaded.alias == "rule-common" {
		t.Fatal("saved wrong model")
	}
	sibling := modelDocument(t, config, workspace, driver.GlobalScope, other)
	if sibling.raw != original || sibling.alias != "rule-common" || sibling.index["provider"]["router"] != "rule-common" ||
		sibling.index["role"]["reviewer"] != "rule-common" {
		t.Fatal("other keys changed")
	}
	next, err := ResolveRulesWithProfile(config, workspace, selected, ref, prompt, nil)
	if err != nil || !reflect.DeepEqual(next.Summary(), summary) || strings.Count(next.Text, "original") != 2 ||
		strings.Count(next.Text, "new body") != 1 || !strings.HasSuffix(next.Text, "project") {
		t.Fatalf("next rules differ: %v", err)
	}
}

func TestModelRuleProjectCreationAndConflict(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	const model = "router/vendor/chat"
	selected := driver.Selection{Driver: driver.NativeID, Provider: "router", Model: model, Role: driver.RoleGeneral}
	read := func() ModelRule { return modelDocument(t, config, workspace, driver.ProjectScope, model) }
	prepare := func(text string) ModelRuleChange {
		t.Helper()
		change, err := read().Prepare("", text, selected, nil, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return change
	}
	first := prepare("first")
	project := filepath.Join(workspace, ".starscode")
	if _, err := os.Stat(project); !os.IsNotExist(err) {
		t.Fatalf("preview created project files: %v", err)
	}
	// An existing, unindexed alias must never be claimed, even if the index is absent.
	writeRuleFixture(t, project, "agents/"+first.alias+"/AGENTS.md", "unrelated")
	if _, err := first.Publish(nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("alias collision: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ruleIndexFile)); !os.IsNotExist(err) {
		t.Fatal("index published before body")
	}
	if raw, err := os.ReadFile(filepath.Join(project, "agents", first.alias, AgentsFilename)); err != nil || string(raw) != "unrelated" {
		t.Fatal("overwrote unrelated file")
	}
	create := prepare("created")
	if _, err := create.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if modelDocument(t, config, workspace, driver.GlobalScope, model).Mapped() {
		t.Fatal("project write modified global mapping")
	}
	stale := prepare("stale")
	winner := prepare("winner")
	if _, err := winner.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := stale.Publish(nil); !errors.Is(err, ErrConflict) || read().Text() != "winner" {
		t.Fatalf("concurrent write: %v", err)
	}
	stale = prepare("stale")
	writeRuleFixture(t, project, ruleIndexFile, read().indexRaw+"\n")
	if _, err := stale.Publish(nil); !errors.Is(err, ErrConflict) || read().Text() != "winner" {
		t.Fatalf("external index: %v", err)
	}
	stale = prepare("stale")
	writeRuleFixture(t, project, "agents/"+read().alias+"/AGENTS.md", "\ufeffwinner")
	if _, err := stale.Publish(nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("external BOM: %v", err)
	}
}

func TestModelRuleConcurrentIndexPublication(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	changes := make([]ModelRuleChange, 2)
	for i, model := range []string{"p/Chat", "p/chat"} {
		doc := modelDocument(t, config, workspace, driver.ProjectScope, model)
		sel := driver.Selection{Driver: driver.NativeID, Provider: "p", Model: model}
		change, err := doc.Prepare("", model, sel, nil, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		changes[i] = change
	}
	start := make(chan struct{})
	errs := make(chan error, len(changes))
	for _, change := range changes {
		go func() {
			<-start
			_, err := change.Publish(nil)
			errs <- err
		}()
	}
	close(start)
	first, second := <-errs, <-errs
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrConflict) {
		t.Fatalf("expected one winner and one conflict: %v, %v", first, second)
	}
	a := modelDocument(t, config, workspace, driver.ProjectScope, "p/Chat")
	b := modelDocument(t, config, workspace, driver.ProjectScope, "p/chat")
	if a.Mapped() == b.Mapped() || a.Mapped() && a.Text() != a.model || b.Mapped() && b.Text() != b.model {
		t.Fatal("index does not name exactly one complete body")
	}
}

func TestModelRuleRejectsUnsafeAndInvalidInputs(t *testing.T) {
	config, workspace, outside := t.TempDir(), t.TempDir(), t.TempDir()
	const model = "router/chat"
	read := func() (ModelRule, error) {
		return ReadModelRule(config, workspace, "catalog", driver.ProjectScope, model, nil)
	}
	for _, raw := range []string{`{"model":{"router/chat":"../outside"}}`, `{"model":{"router/chat":"rule-a","router/chat":"rule-b"}}`, `{"role":{},"unknown":{}}`, `{"model":{"router/chat":"rule-missing"}}`} {
		writeRuleFixture(t, workspace, ".starscode/agents/index.json", raw)
		if _, err := read(); !errors.Is(err, driver.RulesError) {
			t.Fatalf("invalid index %s: %v", raw, err)
		}
	}
	writeRuleFixture(t, workspace, ".starscode/agents/index.json", `{"model":{"router/chat":"rule-a"}}`)
	writeRuleFixture(t, outside, AgentsFilename, "external")
	link := filepath.Join(workspace, ".starscode", "agents", "rule-a")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
			t.Fatalf("junction: %v %s", err, out)
		}
	} else if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("linked alias: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(link, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, AgentsFilename), filepath.Join(link, AgentsFilename)); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("linked body: %v", err)
	}
	project := filepath.Join(workspace, ".starscode")
	writeRuleFixture(t, outside, "index.json", "{}")
	index := filepath.Join(project, ruleIndexFile)
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, "index.json"), index); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("linked index: %v", err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, AgentsFilename), filepath.Join(project, AgentsFilename)); err != nil {
		t.Fatal(err)
	}
	doc := modelDocument(t, config, workspace, driver.GlobalScope, model)
	if _, err := doc.Prepare("", "draft", driver.Selection{Driver: driver.NativeID, Model: model}, nil, "", nil); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("linked project default in preview: %v", err)
	}
	if _, err := ReadModelRule(filepath.Join(workspace, ".starscode"), workspace, "catalog", driver.ProjectScope, model, nil); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("overlap: %v", err)
	}
	global := modelDocument(t, config, "", driver.GlobalScope, model)
	selected := driver.Selection{Driver: driver.NativeID, Model: model}
	for _, bad := range []string{"\xff", "<!-- starscode:block unfinished -->", strings.Repeat("x", driver.MaxRuleFileBytes+1)} {
		if _, err := global.Prepare("", bad, selected, nil, "", nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid document: %v", err)
		}
	}
}
