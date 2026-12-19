package core

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestBasicHandoffSourcePrivacy(t *testing.T) {
	const newKey = "synthetic-handoff-key"
	for _, tc := range []struct {
		name, input, steer, delegation string
	}{
		{"withheld delegation", "question", "", "Authorization: Bearer hidden"},
		{"rotated delegation", "question", "", newKey},
		{"rotated root", newKey, "", ""},
		{"rotated steer", "question", newKey, ""},
		{"withheld steer", "question", "Authorization: Bearer hidden", ""},
		{"sensitive suffix", "question", "", ""},
		{"safe", "question", "follow-up\n```hidden command", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			configure := func(key string) {
				writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
					"options":{"baseURL":"http://127.0.0.1","apiKey":%q},"models":{"model":{}}}},"mcp":{"enabled":false},"chat":%s}`, key, taskTreeChat(2, 8, 0)))
			}
			configure("synthetic-initial-key")
			calls := make(chan driverCall, 1)
			open := func() (*Core, *testListener) {
				t.Helper()
				l := newTestListener()
				c, err := start(t.Context(), config, startOptions{
					listen: l.listen, log: historyDiskLog(t, config), factory: registryTestEngine(calls),
					drivers: []driverAdapter{testAdapter("target", rootViewHandoffDriver{&interactionDriver{}})},
					history: v2DriverRules{"target": {hostTasks: true, handoff: true}},
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close() })
				return c, l
			}
			c, l := open()
			first := sharedTestRun(t, c, calls, dir, "", "first goal\n$ hidden command", func(call driverCall) {
				call.emit(driver.Event{Type: "delta", Text: "safe first answer\n```hidden output"})
			})
			sharedTestRun(t, c, calls, dir, first.TreeID, "earlier "+newKey, func(call driverCall) {
				call.emit(driver.Event{Type: "delta", Text: "hidden middle answer"})
			})
			sharedTestRun(t, c, calls, dir, first.TreeID, tc.input, func(call driverCall) {
				if tc.delegation != "" {
					results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{
						Prompt: tc.delegation, Spec: taskSpec(driver.NativeID, driver.Agent),
						Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
							_, err := opts.TaskStarted(emptyTaskRules())
							return "done", err
						},
					}})
					if err != nil || len(results) != 1 || results[0].Err != nil {
						t.Fatalf("dispatch failed: %v, %+v", err, results)
					}
				}
				if tc.steer != "" {
					ref := call.tasks.Parent
					_, err := c.SteerTurn(session.NewID(), localipc.SteerTurnParams{
						Workspace: dir, TreeID: ref.TreeID, RunID: ref.RunID, StartSeq: ref.Seq, BindingSeq: ref.Seq, Input: tc.steer,
					})
					if err != nil {
						t.Fatal(err)
					}
					tree := c.tree(ref.TreeID)
					defer c.releaseTree(tree)
					claim, err := c.claimSteer(tree.lease.Load())
					if err != nil || claim == nil || claim.Settle(driver.SteerApplied) != nil {
						t.Fatalf("steer not applied: %v", err)
					}
				}
				switch tc.name {
				case "safe":
					call.emit(driver.Event{Type: "delta", Text: "safe latest answer" + strings.Repeat("界", partialTextLimit)})
				case "sensitive suffix":
					call.emit(driver.Event{Type: "delta", Text: "hidden prefix" + strings.Repeat("x", partialTextLimit) + "\nAutho"})
					call.emit(driver.Event{Type: "delta", Text: "rization: Bearer blocked"})
				default:
					call.emit(driver.Event{Type: "delta", Text: "hidden derived answer"})
				}
			})
			configure(newKey)
			p := localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: "target", Model: "test/model"}
			for _, phase := range []string{"hot", "cold"} {
				if phase == "cold" {
					if err := c.Close(); err != nil {
						t.Fatal(err)
					}
					c, l = open()
				}
				limitedParams := p
				limitedParams.NoInputHistory = true
				limited, err := c.PrepareHandoff(limitedParams)
				if err != nil {
					t.Fatal(err)
				}
				full := handoffPrepare(t, versionedPeer(t, l, localipc.GroupCore), p)
				for _, v := range []localipc.PrepareHandoffResult{limited, full} {
					if v.Plan != nil || strings.Contains(v.Body, "hidden derived answer") || strings.Contains(v.Body, "hidden middle answer") || strings.Contains(v.Body, "hidden prefix") || strings.Contains(v.Body, "Bearer hidden") || strings.Contains(v.Body, newKey) || strings.Contains(v.Body, "blocked") {
						t.Fatalf("%s: restricted material or plan in basic preview", phase)
					}
				}
				_, excerpt, ok := strings.Cut(limited.Body, "\nVisible reply excerpt:\n")
				if !ok || len(excerpt) > 4<<10 || strings.Contains(limited.Body, "first goal") || strings.Contains(limited.Body, "follow-up") ||
					!strings.Contains(full.Body, "$ hidden command") || !strings.Contains(full.Body, "```hidden output") || !strings.Contains(full.Body, "first goal") || !strings.Contains(full.Body, "safe first answer") {
					t.Fatalf("%s: basic history scope changed", phase)
				}
				if tc.name == "safe" {
					if !strings.Contains(excerpt, "safe latest answer") || !strings.HasSuffix(excerpt, replyCut) ||
						!strings.Contains(full.Body, "follow-up") || !strings.Contains(full.Body, "safe latest answer") || strings.Count(full.Body, "[reply withheld]") != 1 {
						t.Fatalf("%s: safe material missing or restricted middle reply visible", phase)
					}
				} else if excerpt != "[reply withheld]" || strings.Count(full.Body, "[reply withheld]") != 2 {
					t.Fatalf("%s: dependent reply was not withheld in both paths", phase)
				}
			}
		})
	}
}
