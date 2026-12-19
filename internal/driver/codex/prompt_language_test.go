package codex

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func taskDefinitions(star bool) json.RawMessage {
	tool := dynamicTools(driver.HostTools{TaskRegistered: true}, star, "")[0]
	return json.RawMessage("[" + string(tool) + "]")
}

func TestCodexPromptLanguageRegistration(t *testing.T) {
	host := driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}
	// Ordered compact JSON with project-scope task profiles, before language selection.
	for n, want := range []string{
		"4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945",
		"586253001be00719f46291d732b1448bf79ce48fd072a7b381d20458b9af3862",
		"885da2b48ed62da32219a8b69dc93e3da0a71a5a2635257b6fa38d1437ec04a0",
		"63998c03c2858185c9aee028408e8e8ba52e982cd9ae0f7c2e65bbf94186f21a",
		"60fc7d424bdbb393d6971ba01dd39ba9a91912a7952e4600f202096a87537a81",
	} {
		if got := toolsDigest(dynamicTools(host, false, "")[:n]); got != want {
			t.Errorf("registration changed at %d tools: %s", n, got)
		}
	}
	for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
		for _, star := range []bool{false, true} {
			set := host
			if star {
				set = driver.HostTools{TaskRegistered: true}
			}
			tools := dynamicTools(set, star, lang)
			for i, name := range set.Names("") {
				var def struct {
					Name, Description string
					InputSchema       json.RawMessage
				}
				desc, schema := driver.HostToolText(lang, name, star)
				if json.Unmarshal(tools[i], &def) != nil || def.Name != name || def.Description != desc || string(def.InputSchema) != schema {
					t.Fatalf("incorrect %q registration for %s, star=%t", lang, name, star)
				}
			}
			if star {
				continue
			}
			digest := ToolsSHA256(set, lang)
			if digest != toolsDigest(tools) || (digest == ToolsSHA256(set, "")) != (lang != promptlang.ZH) {
				t.Fatalf("incorrect registration digest for %q", lang)
			}
			spec := driver.TurnSpec{HostTools: set}
			binding := Binding{PriorToolsSHA256: digest}
			if got, err := binding.registrationDigest("thread", spec, tools); err != nil || got != digest {
				t.Fatal(got, err)
			}
			binding.ResumeHandoff = &Progress{TurnID: "turn", ToolsSHA256: digest}
			if got, err := binding.registrationDigest("thread", spec, tools); err != nil || got != digest {
				t.Fatal(got, err)
			}
		}
	}
}

func TestCodexPromptLanguageRoute(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		reader, writer := io.Pipe()
		rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer}, incoming: make(chan rpcRead, 1), writeSlot: make(chan struct{}, 1)}
		ctx, cancel := context.WithTimeout(t.Context(), startupWait)
		done := make(chan struct{})
		launch := agentenv.Launch{Dir: t.TempDir(), CodexRoute: true}
		go func() {
			defer close(done)
			defer writer.Close()
			_, _ = rpc.bindThread(ctx, "", launch, "model", nil, nil, lang)
		}()
		var req struct {
			Method string
			Params map[string]any
		}
		err := json.NewDecoder(reader).Decode(&req)
		cancel()
		reader.Close()
		<-done
		header, _ := req.Params["baseInstructions"].(string)
		if err != nil || req.Method != "thread/start" || req.Params["ephemeral"] != true || req.Params["dynamicTools"] != nil ||
			!strings.Contains(header, lang.Text("禁止执行任务或调用工具", "Never perform the task or invoke tools")) {
			t.Fatalf("bad selection request for %q: %v", lang, err)
		}
	}
}
