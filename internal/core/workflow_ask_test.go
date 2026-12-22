package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowAskApproval(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.HumanGate)
	parent := f.root.tasks.Parent
	step := supplementStep(f.page.StateSeq, nil)
	start := step.RunWorkflow
	step.RunWorkflow = func(ctx context.Context, n AdmittedNode, input string, create bool, opts driver.TurnOptions) (string, error) {
		if _, err := start(ctx, n, input, create, opts); err != nil {
			return "", err
		}
		return "PRIVATE raw", opts.ModelCall.Start("", "", "", true)
	}
	result := dispatchTaskResults(f.root.tasks, f.root.ctx, []driver.TaskWork{step})
	if len(result) != 1 || result[0].Err != nil || result[0].Recall == nil || json.Unmarshal([]byte(result[0].Text), &f.page) != nil {
		t.Fatal("no delivery", result)
	}
	ask := driver.WorkflowAction{Action: "ask", StateSeq: f.page.StateSeq, NodeID: "planet", AttemptNo: 1, PortID: "doc", Question: "PRIVATE why"}
	f.act(t, ask, "", true)
	if f.result.Err != askUndelivered || result[0].Recall.Received() != nil {
		t.Fatal("unsigned version accepted")
	}
	bad := ask
	bad.AttemptNo++
	f.act(t, bad, "", true)
	if f.result.Err != askUndelivered {
		t.Fatal("accepted another version")
	}
	out := make(chan []driver.TaskResult, 1)
	go func() {
		out <- dispatchTaskResults(f.root.tasks, f.root.ctx, []driver.TaskWork{{Workflow: &ask, NotebookApprovalRequired: true}})
	}()
	run := localipc.StartTurnResult{TreeID: parent.TreeID, RunID: parent.RunID}
	request := awaitTaskInteraction(t, f.c, run, localipc.ApprovalKind)
	d, err := f.c.GetInteraction(request)
	if err != nil || !strings.Contains(d.Interaction.Summary, "PRIVATE why") || !strings.Contains(d.Interaction.Summary, "test/model") ||
		strings.Contains(d.Interaction.Summary, "PRIVATE raw") || !strings.Contains(d.Interaction.Summary, "费用") {
		t.Fatal("wrong disclosure", err)
	}
	if err := answerFixture(f.c, request, "deny"); err != nil {
		t.Fatal(err)
	}
	if result := <-out; len(result) != 1 || result[0].Err != askDenied {
		t.Fatal("approval denial lost", result)
	}
	f.act(t, ask, "", true)
	if f.result.Err != askUsed {
		t.Fatal("denial can be retried")
	}
	recovered := f.checkPublicAndReplay(t)
	if len(recovered.notebook.followups) != 1 || recovered.workflow.FollowupAttempts != 0 {
		t.Fatal("wrong recovered request or debit")
	}
	cold := emptyTree(parent.TreeID)
	for _, event := range readTree(t, f.log, parent.TreeID) {
		record, err := decodeVersionedTreeRecord(event, cold.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		if r, ok := record.(interactionRequestRecord); ok && r.Followup != nil {
			mixed := r
			mixed.Gate = new(workflow.Gate)
			if _, err := cold.project(event.Seq, mixed, f.c.history); err == nil {
				t.Fatal("mixed gate accepted")
			}
			mixed = r
			mixed.AcceptanceSHA256 = r.Followup.QuestionSHA256
			if _, err := cold.project(event.Seq, mixed, f.c.history); err == nil {
				t.Fatal("mixed acceptance accepted")
			}
			return
		}
		v, err := cold.project(event.Seq, record, f.c.history)
		if err != nil {
			t.Fatal(err)
		}
		cold.applyCommitted(v, record, f.c.history, event.At)
	}
	t.Fatal("approval not recorded")
}

func TestWorkflowAskNative(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		attempts, steps, calls int
	}{
		{"success", 3, 8, 1},
		{"approval", 3, 9, 1},
		{"throttled", 3, 7, 1},
		{"cancelled", 3, 7, 1},
		{"graph limit", 2, 6, 0},
		{"finish reserve", 3, 5, 0},
		// Step, planet and the next supervisor request cost three steps.
		// Reading first costs one more, leaving four, four and three at ask.
		{"unread supplement", 3, 7, 0},
		{"read supplement", 3, 8, 1},
		{"ack reserve", 3, 7, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			var sent, seen atomic.Int32
			approval := tc.name == "approval"
			unread := tc.name == "unread supplement"
			readFirst := tc.name == "read supplement" || tc.name == "ack reserve"
			success := tc.name == "success" || approval || tc.name == "read supplement"
			model, wire := "test/planet", "wire-planet"
			if approval {
				model, wire = "test/model", "model" // must remain auxiliary even with the same model as the star
			}
			var afterStep, latest atomic.Int64
			interrupted := tc.name == "cancelled"
			cancelRun := make(chan func(), 1)
			supplement := make(chan func(), 1)
			read := worktreeTool("task_notebook", "requirements", `{"action":"read","section":"requirements","offset":0}`)
			provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
				if strings.HasPrefix(input, "Execute this workflow step") {
					if unread || readFirst {
						(<-supplement)()
					}
					writeSelectionReply(w, `{"outputs":[`+artifactDoc+`"text":"PRIVATE raw"}],"report":"PRIVATE report"}`)
					return
				}
				if len(req.Tools) == 0 && len(req.Messages) == 1 {
					sent.Add(1)
					if req.Model != wire || !strings.Contains(input, "PRIVATE raw") || !strings.Contains(input, "PRIVATE why") ||
						strings.Contains(input, "PRIVATE report") || strings.Contains(input, "PRIVATE start") ||
						strings.Contains(input, "PRIVATE rule") || strings.Contains(input, "PRIVATE extra") {
						t.Errorf("wrong isolated context or binding: %+v", req)
					}
					if interrupted {
						(<-cancelRun)()
					} else if !success {
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"PRIVATE answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`)
					return
				}
				var page workflowPage
				if last.ToolCallID == "" {
					if json.Unmarshal([]byte(input), &page) != nil {
						t.Error("missing state")
					}
					writeSelectionReply(w, "", worktreeTask("step", fmt.Sprintf(`{"action":"step","state_seq":"%d","node_id":"planet"}`, page.StateSeq)))
					return
				}
				if last.ToolCallID == "finish" {
					writeSelectionReply(w, "done")
					return
				}
				ack := worktreeTool("task_notebook", "ack", fmt.Sprintf(`{"action":"ack_requirements","through_seq":"%d"}`, latest.Load()))
				var wrap map[string]string
				if last.ToolCallID == "ack" {
					if json.Unmarshal([]byte(last.Content), &page) != nil || page.PendingRequirements != 0 || page.StateSeq <= afterStep.Load() {
						t.Error("supplement not acknowledged")
					}
				} else if last.ToolCallID == "read" {
					if !strings.Contains(last.Content, "PRIVATE raw") {
						t.Error("missing individually approved artifact")
					}
					page.StateSeq = afterStep.Load()
				} else if last.ToolCallID == "requirements" {
					if !strings.Contains(last.Content, "PRIVATE extra") {
						t.Error("missing supplement")
					}
					if unread {
						writeSelectionReply(w, "", ack)
						return
					}
					page.StateSeq = afterStep.Load()
				} else if json.Unmarshal([]byte(last.Content), &wrap) != nil || json.Unmarshal([]byte(wrap["result"]), &page) != nil {
					t.Errorf("%s: no page: %s", last.ToolCallID, last.Content)
					writeSelectionReply(w, "stop")
					return
				}
				ask := fmt.Sprintf(`{"action":"ask","state_seq":"%d","node_id":"planet","attempt_no":1,"port_id":"doc","question":"PRIVATE why"}`, page.StateSeq)
				switch last.ToolCallID {
				case "step":
					afterStep.Store(page.StateSeq)
					latest.Store(page.RequirementsSeq)
					if approval {
						if len(page.Inline) != 0 || len(page.Artifacts) != 1 {
							t.Error("automatic artifact disclosure or missing metadata")
							writeSelectionReply(w, "stop")
							return
						}
						args := fmt.Sprintf(`{"action":"read_artifact","node_id":"planet","attempt_no":1,"port_id":"doc","sha256":%q}`, page.Artifacts[0].SHA256)
						writeSelectionReply(w, "", worktreeTool("task_notebook", "read", args))
						return
					}
					if len(page.Inline) != 1 {
						t.Error("planet text missing")
					}
					if readFirst {
						writeSelectionReply(w, "", read)
						return
					}
					fallthrough
				case "read", "requirements":
					writeSelectionReply(w, "", worktreeTask("ask", ask))
					return
				case "ask":
					seen.Add(1)
					if (page.Followup != nil) != (success && !approval) || page.Followup != nil && (page.Followup.Answer != "PRIVATE answer" || page.Followup.Source != "planet") ||
						page.Supervision == "" || len(page.Inline) != 0 {
						t.Errorf("unexpected answer: %s", last.Content)
					}
					if unread {
						if sent.Load() != 0 || page.StateSeq != afterStep.Load() || page.NextAction != "read_requirements" ||
							page.Usage["ask"] != "" || !strings.Contains(page.Supervision, "requirements") {
							t.Errorf("unread supplement: sent=%d state=%d->%d hint=%s", sent.Load(), afterStep.Load(), page.StateSeq, page.Supervision)
						}
						writeSelectionReply(w, "", read)
						return
					}
					if readFirst {
						if tc.calls == 0 && !strings.Contains(page.Supervision, "Insufficient budget") {
							t.Errorf("wrong reason after reading: %s", page.Supervision)
						}
						writeSelectionReply(w, "", ack)
						return
					}
					if tc.calls != 0 {
						writeSelectionReply(w, "", worktreeTask("again", ask))
						return
					}
				case "again":
					if page.Followup != nil || !strings.Contains(page.Supervision, "Already requested") {
						t.Errorf("resubmission not rejected: %s", last.Content)
					}
					if success {
						args := fmt.Sprintf(`{"action":"complete","state_seq":"%d","checks":[{"requirement_seq":"1","verdict":"verified","basis":"PRIVATE answer","evidence_ref":{"node_id":"planet","attempt_no":1,"port_id":"doc"}}]}`, page.StateSeq)
						writeSelectionReply(w, "", worktreeTask("copy", args))
						return
					}
				case "copy":
					if page.Acceptance != nil || !page.CanComplete {
						t.Error("copied follow-up accepted as independent verification")
					}
				case "ack":
				default:
					t.Error("unexpected action")
				}
				writeSelectionReply(w, "", worktreeTask("finish", fmt.Sprintf(`{"action":"complete","state_seq":"%d"}`, page.StateSeq)))
			})
			permissions := "{}"
			if approval {
				permissions = `{"ask":["task_notebook"]}`
			}
			settings := fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"model":{},"planet":{"id":"wire-planet"}}}},"mcp":{"enabled":false},"chat":%s,"permissions":%s}`, provider.URL, schedulerChat(1, 2, 4, tc.steps), permissions)
			writeSelectionConfig(t, config, settings)
			log := memorySQLite(t)
			c := startTestCore(t, config, newTestListener(), log, openNative)
			planet := treeProfileTemplate(workflow.Planet, "PRIVATE rule")
			planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: model}
			save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, "supervise"), planet)
			g := &save.Workflow
			g.Nodes, g.Edges, g.TerminalIDs = g.Nodes[1:], g.Edges[:1], []string{"planet"}
			g.Limits.MaxTotalAttempts = tc.attempts
			g.Nodes[1].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
			ref := savePermissionGraph(t, c, save)
			grant := permissionReport(t, c, localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref, ShareTaskReports: true})
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "PRIVATE start", PromptLanguage: "en", ShareTaskReports: true, AcceptedPermissionDigest: grant.Digest})
			if err != nil {
				t.Fatal(err)
			}
			supplement <- func() {
				v, err := c.WorkflowView(t.Context(), localipc.WorkflowViewParams{Workspace: dir, TreeID: run.TreeID})
				if err == nil {
					err = c.WorkflowSupplement(localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, ExpectedStateSeq: v.WorkflowView.StateSeq, Input: "PRIVATE extra"})
				}
				if err != nil {
					t.Error(err)
				}
			}
			cancelRun <- func() {
				if err := c.CancelRun(localipc.RunParams(run)); err != nil {
					t.Error(err)
				}
			}
			if approval {
				for i := range 2 {
					p := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
					d, err := c.GetInteraction(p)
					if err != nil || strings.Contains(d.Interaction.Summary, "PRIVATE why") != (i == 1) {
						t.Fatal("artifact read and paid request must be authorized separately", err)
					}
					if err := answerFixture(c, p, "allow"); err != nil {
						t.Fatal(err)
					}
				}
			}
			waitTaskLease(t, c, run)
			if interrupted {
				requireStatus(t, c, localipc.RunParams(run), cancelled)
			} else {
				requireStatus(t, c, localipc.RunParams(run), completed)
			}
			if int(sent.Load()) != tc.calls || (seen.Load() == 1) == interrupted {
				t.Fatalf("sent=%d received=%d", sent.Load(), seen.Load())
			}
			cold := emptyTree(run.TreeID)
			for _, event := range readTree(t, log, run.TreeID) {
				if bytes.Contains(event.Payload, []byte("PRIVATE")) {
					t.Fatalf("body in ledger %s", event.Type)
				}
				record, err := decodeVersionedTreeRecord(event, cold.interactionVersion)
				if err != nil {
					t.Fatal(event.Type, err)
				}
				view, err := cold.project(event.Seq, record, c.history)
				if err != nil {
					t.Fatal(event.Type, err)
				}
				main := cold.calls[run.TreeID]
				cold.applyCommitted(view, record, c.history, event.At)
				if call, ok := record.(modelCallRecord); ok && call.Followup != nil {
					next := cold.calls[run.TreeID]
					if main.mainCall != next.mainCall || main.mainBudget != next.mainBudget {
						t.Fatal("overwrote supervisor call")
					}
					if _, err := cold.project(event.Seq+1, record, c.history); err == nil {
						t.Fatal("replayed follow-up")
					}
				}
			}
			if cold.workflow.Completed == interrupted || cold.workflow.TotalAttempts != 2+tc.calls || cold.workflow.FollowupAttempts != tc.calls ||
				cold.workflow.Nodes["planet"].AttemptNo != 1 || len(cold.notebook.artifacts) != 1 || len(cold.notebook.followups) != tc.calls {
				t.Fatalf("wrong replayed attempts, delivery or completion: %+v", cold.workflow)
			}
			page, err := c.readNotebook(t.Context(), cold, "progress", 0)
			raw, _ := json.Marshal(page)
			if err != nil || strings.Contains(string(raw), "PRIVATE answer") != success || strings.Contains(string(raw), "PRIVATE why") != success {
				t.Fatalf("progress=%s %v", raw, err)
			}
			if success {
				writeSelectionConfig(t, config, strings.Replace(settings, provider.URL, provider.URL+"/other", 1))
				page, err = c.readNotebook(t.Context(), cold, "progress", 0)
				raw, _ = json.Marshal(page)
				if err != nil || strings.Contains(string(raw), "PRIVATE answer") || strings.Contains(string(raw), "PRIVATE why") {
					t.Fatal("reply survived a changed model binding", err)
				}
			}
			got, err := c.TurnUsage(t.Context(), localipc.TurnUsageParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: cold.view.Seq})
			if err != nil {
				t.Fatal(err)
			}
			aux := 0
			for _, row := range got.TurnUsage.Rows {
				if row.Scope == "auxiliary" {
					aux++
					if row.Call == nil || row.Call.ModelID != wire || row.Call.Purpose != "workflow" || row.TaskID != run.TreeID || row.Summary.Calls != 1 ||
						success && (row.Summary.TotalTokens == nil || *row.Summary.TotalTokens != 15) {
						t.Fatalf("bad auxiliary usage %+v", row)
					}
				}
			}
			if aux != tc.calls {
				t.Fatalf("lost usage %+v", got.TurnUsage)
			}
		})
	}
}
