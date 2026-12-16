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
	// Original ordered compact JSON, before language selection.
	for n, want := range []string{
		"4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945",
		"ba0bb2f6354e3f5a84cff7cd97b21bfdf3f0e1a95f5a28c2a07351c42e03e936",
		"25e0f7469b6344fbbd44a8ef549d3d24515acd5be4cdf9c9b3c8f4a13a6c85bd",
		"0348444c9f5d3a5ac1f63b96ca5ac4efb45efb81b41688afddc121cd703c5918",
		"87e1621fe33bde78d1d8dcb2e357e055ce12cf75c2505a2c5f74a5b852ffa751",
	} {
		if got := toolsDigest(dynamicTools(host, false, "")[:n]); got != want {
			t.Fatalf("registration changed at %d tools: %s", n, got)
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
			spec := driver.TurnSpec{HostTools: set, PriorToolsSHA256: digest}
			if got, err := registrationDigest("thread", spec, tools); err != nil || got != digest {
				t.Fatal(got, err)
			}
			spec.ResumeHandoff = &driver.ResumePoint{TurnID: "turn", ToolsSHA256: digest}
			if got, err := registrationDigest("thread", spec, tools); err != nil || got != digest {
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
