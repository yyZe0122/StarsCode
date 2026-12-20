package claude

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestOfficialEffortClaudeRoute(t *testing.T) {
	const level = "Fresh.A_2-3"
	if _, err := Route(t.Context(), agentenv.Launch{}, testModel, level, "fixture", promptlang.EN); err != driver.InvalidSelection {
		t.Fatal("unverified routing preference reached startup", err)
	}
	f := newFixture(t, "route")
	launch, err := agentenv.PrepareContext(t.Context(), f.instance, f.configDir, f.workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	defer launch.Use.Release()
	// Only the fake CLI receives this synthetic local discovery result.
	launch.LocalAuth, launch.OfficialScope = true, "fixture"
	launch.EffortPermit = &agentenv.EffortPermit{Product: ID, Model: testModel, Level: level,
		Verify: func(installation, scope string, _ agentenv.Account) bool {
			return installation == "" || scope == "fixture" && installation == agentenv.ProgramID(ID, launch.Path, launch.ClaudeVersion)
		}}
	if _, err := Route(t.Context(), launch, testModel, level, "fixture", promptlang.EN); err != nil {
		t.Fatal(err)
	}
	args := f.eventsOf(t, "session")[0].Args
	at := slices.Index(args, "--effort")
	if at < 0 || at+1 >= len(args) || args[at+1] != level || args[slices.Index(args, "--model")+1] != testModel ||
		args[slices.Index(args, "--permission-mode")+1] != "dontAsk" {
		t.Fatal("routing arguments changed", args)
	}
}

func TestOfficialEffortClaudeInitialize(t *testing.T) {
	const reply = `{"type":"control_response","response":{"request_id":"models-1","subtype":"success","response":{
		"claude_code_version":"%s","models":[
		{"value":"exact","displayName":"Alias","resolvedModel":"other","supportedEffortLevels":["low","medium","high","xhigh","max","ultra","persistent","V2.A-b_4","high","--flag"," high",1,null]},
		{"value":"other","supportsEffort":false,"supportedEffortLevels":["high"]},
		{"value":"bool","supportsEffort":true},{"value":"raw","supportsEffort":true,"supportedEffortLevels":["Minimal"]}]}}}`
	frame := strings.ReplaceAll(fmt.Sprintf(reply, agentenv.ClaudeVersion), "\n", "") + "\n"
	got, err := readModelList(strings.NewReader(frame), agentenv.ClaudeVersion, nil)
	if err != nil || len(got) != 4 || got[0].ID != "exact" || !slices.Equal(got[0].Efforts, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent", "V2.A-b_4"}) ||
		len(got[1].Efforts) != 0 || len(got[2].Efforts) != 0 || !slices.Equal(got[3].Efforts, []string{"Minimal"}) {
		t.Fatalf("wrong Claude projection: %+v %v", got, err)
	}
	for _, level := range got[0].Efforts {
		args := withEffort([]string{"--model", got[0].ID}, level)
		if !slices.Equal(args, []string{"--model", "exact", "--effort", level}) {
			t.Fatal(args)
		}
	}
	row := providerconfig.Fields{"value": "one"}
	if _, err := projectModels([]any{row, row}); err == nil {
		t.Fatal("duplicate model accepted")
	}
	levels := []any{}
	for n := range 33 {
		levels = append(levels, fmt.Sprintf("e%d", n))
		row["supportedEffortLevels"] = levels
		if _, err := projectModels([]any{row}); (err == nil) != (len(levels) <= 32) {
			t.Fatalf("wrong cap at %d", len(levels))
		}
	}
}
