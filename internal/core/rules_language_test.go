package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRuleLanguageOfficialAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	program := filepath.Join(config, "never-installed.exe")
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{
		"test":{"options":{"baseURL":"https://example.invalid"}},
		"kimi":{"driver":"acp","acp_profile":"kimi-code","executable":%[1]q},
		"agy":{"driver":"antigravity","auth_mode":"local","executable":%[1]q}},
		"chat":{"max_iterations":0},"mcp":{"enabled":true}}`, program))
	c := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
	// Exercise rule admission without probing a locally authenticated release.
	agy := c.drivers[providerconfig.AntigravityDriver]
	agy.prepare = func(_ *Core, _ *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
		selected.Provider = "agy"
		return driverBinding{selection: selected, modelID: "chat", address: "local"}, nil
	}
	c.drivers[providerconfig.AntigravityDriver] = agy
	for _, target := range []struct{ id, model string }{{providerconfig.ACPDriver, acpTestModel}, {providerconfig.AntigravityDriver, "agy/chat"}} {
		for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
			p := localipc.StartTurnParams{Workspace: dir, Driver: &target.id, Model: &target.model, PromptLanguage: lang}
			writeCoreRule(t, config, providerconfig.AgentsFilename, "<!-- starscode:defaults -->\n")
			choices, err := c.chooseRoot(p, dir, driver.Selection{}, nil, treeLimits{}, false)
			if err != nil {
				t.Fatal(err)
			}
			c.releaseSnapshot(choices[0].snapshot)
			if rules := choices[0].spec.Rules; rules.Text == "" || rules.Summary().Delivery.State != driver.RulesPrepared {
				t.Fatalf("%s %q: expected prepared rules", target.id, lang)
			}
			writeCoreRule(t, config, providerconfig.AgentsFilename, "")
			roots, err := c.chooseRoot(p, dir, driver.Selection{}, nil, treeLimits{}, false)
			if err != nil {
				t.Fatal(err)
			}
			c.releaseSnapshot(roots[0].snapshot)
			rules := roots[0].spec.Rules
			if rules.Text != "" || rules.SHA256() != emptyRuleHash || rules.Summary().Delivery.State != driver.RulesEmpty {
				t.Fatalf("%s %q: unexpected rules after clearing defaults", target.id, lang)
			}
		}
	}
}

func TestRuleLanguageCandidateDeliveryAndReplay(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	profile := func(kind agentprofile.Kind, first, second string) driver.ProfileRef {
		p := treeProfileTemplate(kind, string(kind))
		p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/" + first}
		p.Fallbacks = []agentprofile.Binding{{Driver: driver.NativeID, Model: "test/" + second}}
		return writeRootProfile(t, config, p)
	}
	star := profile(agentprofile.Star, "a", "b")
	planet, _ := json.Marshal(profile(agentprofile.Planet, "c", "d"))
	writeCoreRule(t, config, "agents/index.json", `{"model":{"test/a":"rule-a","test/b":"rule-b","test/c":"rule-c","test/d":"rule-d"}}`)
	for _, model := range []string{"a", "b", "c", "d"} {
		writeCoreRule(t, config, "agents/rule-"+model+"/AGENTS.md", model)
	}
	expected := func(lang promptlang.Language, model string) string {
		prompt := "star"
		if model == "c" || model == "d" {
			prompt = "planet"
		}
		return providerconfig.RulesPreamble(lang, []driver.RuleSource{{Level: driver.ProfileRules, KeptRunes: len(prompt)}}) +
			"\n\n### global/model\n" + model + "\n\n### profile\n" + prompt
	}
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		lang := promptlang.ZH
		if input == "again" {
			lang = promptlang.EN
		}
		if !strings.HasSuffix(req.Messages[0].Content, "\n\n"+expected(lang, req.Model)) {
			t.Errorf("wrong %q rules on model %s", lang, req.Model)
		}
		switch {
		case req.Model == "a" || req.Model == "c":
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
		case req.Model == "b" && input == "first" && last.Role == providerapi.RoleUser:
			writeSelectionReply(w, "", worktreeTask("child", fmt.Sprintf(`{"prompt":"delegate","profile_ref":%s}`, planet)))
		default:
			writeSelectionReply(w, "done")
		}
	})
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/a","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":%q},"models":{"a":{},"b":{},"c":{},"d":{}}}},"chat":%s,"mcp":{"enabled":false}}`, server.URL, taskTreeChat(2, 8, 16)))
	log, listener := historyDiskLog(t, config), newTestListener()
	c := startTestCore(t, config, listener, log, openNative)
	first, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "first", ProfileRef: &star, PromptLanguage: promptlang.ZH})
	if err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, listener, first, completed)
	again, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "again", SessionID: &first.TreeID, PromptLanguage: promptlang.EN})
	if err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, listener, again, completed)
	check := func(c *Core, run localipc.StartTurnResult, lang promptlang.Language, models ...string) {
		t.Helper()
		var after int64
		for _, model := range models {
			rows := queryRules(t, c, run, after)
			text := expected(lang, model)
			var summary rulesRecord
			if len(rows) != 1 || rows[0].State != driver.RulesApplied || json.Unmarshal(rows[0].Rules, &summary) != nil ||
				summary.Bytes != len(text) || summary.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
				t.Fatalf("wrong %q receipt for model %s: %+v", lang, model, rows)
			}
			after = rows[0].StartSeq
		}
		if len(queryRules(t, c, run, after)) != 0 {
			t.Fatal("duplicate rule start")
		}
	}
	check(c, first, promptlang.ZH, "a", "b", "c", "d")
	check(c, again, promptlang.EN, "b")
	// Each fixture body is ASCII, so its exact byte count is the lower bound.
	state := emptyTree(first.TreeID)
	for _, event := range readTree(t, log, first.TreeID) {
		record, err := decodeVersionedTreeRecord(event, state.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		var rules *rulesRecord
		switch row := record.(type) {
		case startRecord:
			rules = row.Rules
		case outputRecord:
			rules = row.Rules
		case candidateSwitchRecord:
			rules = row.Rules
		case rulesReceiptRecord:
			row.SHA256 = emptyRuleHash
			projectProfileRow(t, state, event.Type, row, false)
		}
		if rules != nil {
			size := rules.Bytes
			rules.Bytes--
			projectProfileRow(t, state, event.Type, record, false)
			rules.Bytes = size + 3*(rules.Sources[0].KeptRunes+rules.Sources[1].KeptRunes) + 1
			projectProfileRow(t, state, event.Type, record, false)
			rules.Bytes = size
		}
		projectProfileRow(t, state, event.Type, record, true)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, config, "agents/index.json", "invalid today")
	cold := startTestCore(t, config, newTestListener(), historyDiskLog(t, config), noACPBackend(t))
	check(cold, first, promptlang.ZH, "a", "b", "c", "d")
	check(cold, again, promptlang.EN, "b")
}
