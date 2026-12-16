package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPromptLanguageSeed(t *testing.T) {
	for _, tc := range []struct {
		lang   promptlang.Language
		source string
	}{{promptlang.ZH, "text"}, {promptlang.EN, "text"}, {promptlang.ZH, "path"}, {promptlang.EN, "empty"}} {
		lang := tc.lang
		t.Run(string(lang)+"/"+tc.source, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeSelectionConfig(t, config, `{"model":"test/vision","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},"models":{"vision":{"imageInput":true}}}}}`)
			star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
			star.OutputModalities, planet.InputModalities = []string{"text", "image"}, []string{"text", "image"}
			save := workflowForCore(t, config, star, planet)
			w := &save.Workflow
			w.Nodes, w.Edges, w.TerminalIDs, w.Limits.MaxTotalAttempts = w.Nodes[1:], w.Edges[:1], []string{"planet"}, 2
			ports := []workflow.Port{
				{PortID: "task_summary", TypeID: "task_summary", Modality: "text"},
				{PortID: "notes", TypeID: "task_summary", Modality: "text"},
				{PortID: "photo", TypeID: "source", Modality: "image"},
			}
			w.Nodes[0].Outputs, w.Nodes[1].Inputs = ports, ports
			w.Nodes[1].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
			for _, p := range ports {
				w.Edges = append(w.Edges, workflow.Edge{EdgeID: p.PortID, Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: p.PortID, InputPort: p.PortID})
			}
			// Sort the summary beyond the first page. Unconnected outputs
			// must be published too, but never reach the planet.
			for i := range 64 {
				w.Nodes[0].Outputs = append(w.Nodes[0].Outputs, workflow.Port{PortID: fmt.Sprintf("extra%02d", i), TypeID: "draft", Modality: "text"})
			}
			log := session.NewMemoryTreeLog()
			c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
			saved, err := c.WorkflowSave(t.Context(), save)
			if err != nil {
				t.Fatal(err)
			}
			data := []byte("\x89PNG\r\n\x1a\n")
			up, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: "image/png", Data: data})
			if err != nil {
				t.Fatal(err)
			}
			const original = "SUPERVISOR ONLY / 请检查订单导出"
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Input: original, PromptLanguage: lang,
				Ref:            workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision},
				SeedAttachment: &localipc.SeedAttachment{PortID: "photo", MediaID: up.MediaID}})
			if err != nil {
				t.Fatal(err)
			}
			root := <-calls
			defer close(root.finish)
			var page workflowPage
			if root.lang != lang || !root.tasks.WorkflowStar || json.Unmarshal([]byte(root.request.Input), &page) != nil || page.Input != original ||
				!page.CanSeed || page.NextAfterID == "" || slices.Contains(page.SeedOutputs, ports[0]) {
				t.Fatal("invalid initial supervision page")
			}

			act := func(work driver.TaskWork, reject bool) workflowPage {
				t.Helper()
				out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{work})
				var next workflowPage
				if err != nil || len(out) != 1 || (out[0].Err != nil) != reject || strings.Contains(out[0].Text, "PRIVATE") ||
					json.Unmarshal([]byte(out[0].Text), &next) != nil || next.Input != "" {
					t.Fatalf("unexpected %s result: %+v, %v", work.Workflow.Action, out, err)
				}
				return next
			}
			all := page.SeedOutputs
			for page.NextAfterID != "" {
				previous := page
				page = act(driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "state", AfterID: previous.NextAfterID}}, false)
				if page.StateSeq != previous.StateSeq || !page.CanSeed || page.NextAfterID == previous.NextAfterID {
					t.Fatal("inconsistent seed pagination")
				}
				all = append(all, page.SeedOutputs...)
			}
			if len(all) != len(w.Nodes[0].Outputs) || all[len(all)-1] != ports[0] {
				t.Fatal("lost paged declarations")
			}
			summary := "PRIVATE 目标是核对导出，限只读，交付清单"
			if tc.source == "empty" {
				summary = ""
			}
			const notes = "PRIVATE Reference notes – keep as written"
			type output struct {
				workflow.Port
				Text *string `json:"text,omitempty"`
				Path string  `json:"path,omitempty"`
			}
			var outputs []output
			for _, port := range all {
				item := output{Port: port, Text: new("PRIVATE unrelated")}
				switch port {
				case ports[0]:
					// The instruction asks for nonblank text. The existing text
					// port grammar still admits a relative file or an empty body.
					item.Text = &summary
					if tc.source == "path" {
						item.Text, item.Path = nil, "summary.txt"
						writeWorktreeFixture(t, filepath.Join(dir, item.Path), summary)
					}
				case ports[1]:
					item.Text = new(notes)
				case ports[2]:
					item.Text = nil
				}
				outputs = append(outputs, item)
			}
			seed := func(seq int64, items []output, reject bool) workflowPage {
				t.Helper()
				raw, _ := json.Marshal(items)
				return act(driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "seed", StateSeq: seq, Outputs: raw}}, reject)
			}
			seq := page.StateSeq
			missing := outputs[:len(outputs)-1]
			for _, bad := range []workflowPage{
				seed(seq+1, outputs, true),
				seed(seq, missing, true),
				seed(seq, append(slices.Clone(missing), outputs[0]), true),
			} {
				if !bad.CanSeed || bad.StateSeq != seq || len(bad.Artifacts) != 0 {
					t.Fatal("invalid seed published a partial result")
				}
			}
			page = seed(seq, outputs, false)
			if tc.source == "path" {
				writeWorktreeFixture(t, filepath.Join(dir, "summary.txt"), "PRIVATE changed after publication")
			}
			if page.CanSeed || page.StateSeq <= seq || seed(page.StateSeq, outputs, true).StateSeq != page.StateSeq {
				t.Fatal("duplicate seed changed state")
			}
			step := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: page.StateSeq}}
			step.RunWorkflow = func(ctx context.Context, node AdmittedNode, prompt string, _ bool, opts driver.TurnOptions) (string, error) {
				if !opts.WorkflowPlanet || opts.PromptLanguage != lang || opts.Media == nil || opts.Media.MediaID != up.MediaID ||
					!strings.HasPrefix(prompt, lang.Text("按角色指令", "Execute this workflow step")) ||
					!strings.Contains(prompt, "128 KiB") || !strings.Contains(prompt, "changes_requested") || strings.Contains(prompt, "SUPERVISOR ONLY") ||
					strings.Contains(prompt, "PRIVATE unrelated") || strings.Contains(prompt, up.MediaID) {
					return "", errors.New("wrong planet scope")
				}
				type version workflow.Input
				var payload struct {
					Inputs []struct {
						version
						Text *string
					}
					Outputs []workflow.Port
				}
				if err := json.Unmarshal([]byte(prompt[strings.LastIndexByte(prompt, '\n')+1:]), &payload); err != nil || len(payload.Inputs) != 3 ||
					!slices.Equal(payload.Outputs, w.Nodes[1].Outputs) {
					return "", errors.New("invalid planet data")
				}
				texts := map[string]string{"task_summary": summary, "notes": notes}
				for _, in := range payload.Inputs {
					if in.NodeID != "star" || in.AttemptNo != 1 || in.OutputPort != in.InputPort {
						t.Error("wrong input binding")
					}
					if in.InputPort == "photo" {
						if in.Text != nil || in.SHA256 != up.SHA256 || in.Modality != "image" {
							t.Error("wrong image version")
						}
						continue
					}
					want, ok := texts[in.InputPort]
					delete(texts, in.InputPort)
					if !ok || in.TypeID != "task_summary" || in.Modality != "text" || in.Text == nil || *in.Text != want ||
						in.Bytes != len(want) || in.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
						t.Error("wrong text version")
					}
				}
				if len(texts) != 0 {
					t.Error("missing connected text input")
				}
				if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
					return "", err
				}
				if b, err := opts.ReadMedia(ctx, *opts.Media); err != nil || !bytes.Equal(b, data) {
					t.Error("wrong media")
				}
				return `{"outputs":[` + artifactDoc + `"text":"PRIVATE delivered"}],"review":"approved"}`, nil
			}
			page = act(step, false)
			if !page.CanComplete {
				t.Fatal("step did not deliver its output and review")
			}
			act(driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "complete", StateSeq: page.StateSeq}}, false)
			root.finish <- nil
			waitTaskLease(t, c, run)
			rows := readTree(t, log, run.TreeID)
			if countMethod(eventKinds(rows), workflowSeeded) != 1 {
				t.Fatal("expected one publication")
			}
			for _, row := range rows {
				if bytes.Contains(row.Payload, []byte("PRIVATE")) {
					t.Fatal("artifact text in log")
				}
			}
		})
	}
}
