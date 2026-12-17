package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestModelUsageAndIndependentRouting(t *testing.T) {
	for _, memory := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%t", memory), func(t *testing.T) {
			config, a, b := t.TempDir(), t.TempDir(), t.TempDir()
			var chats atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Model  string
					Stream bool
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if !req.Stream {
					fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"invalid choice"},"finish_reason":"stop"}]}`)
					return
				}
				prompt, read := 10, 8
				if req.Model == "wire-main" && chats.Add(1) == 2 {
					prompt, read = 90, 0
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d},"completion_tokens":1,"total_tokens":%d}}`+"\n\ndata: [DONE]\n\n", prompt, read, prompt+1)
			}))
			defer server.Close()
			writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/main","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"main":{"id":"wire-main"},"other":{"id":"wire-other"}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
			ref := writeRootProfile(t, config, treeProfileTemplate(agentprofile.Star, "private prompt"))
			before := indexFiles(t, config)
			var c *Core
			if memory {
				c, _, _ = openWorkspaceIndexClient(t, config, true)
			} else {
				c = startTestCore(t, config, newTestListener(), nil, nil)
			}
			p := localipc.StartTurnParams{Workspace: a, Input: "private question", ProfileRef: &ref}
			if got, err := c.StartTurn(p); !errors.Is(err, errStarRoute) || got != (localipc.StartTurnResult{}) {
				t.Fatalf("invalid selection = %+v, %v", got, err)
			}
			var ids []string
			partial, err := c.routing.Scan(t.Context(), func(string) bool { return true }, func(id string) { ids = append(ids, id) })
			if err != nil || partial || len(ids) != 1 {
				t.Fatalf("independent calls = %v, partial=%t, %v", ids, partial, err)
			}
			record, err := c.routing.Read(t.Context(), ids[0])
			if err != nil || !record.Failed || record.TreeID != "" || record.ModelID != "wire-main" || record.Usage != (providerapi.Usage{}) {
				t.Fatalf("failed route = %+v, %v", record, err)
			}
			if err := c.routing.Save(t.Context(), record); err != nil {
				t.Fatal(err)
			}
			p.Model = new("test/other")
			drawingTurn(t, c, p, completed)
			var keys []string
			for _, dir := range []string{a, b} {
				_, _, id, err := resolveWorkspace(dir)
				if err != nil {
					t.Fatal(err)
				}
				keys = append(keys, workspaceKey(id))
				drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, Input: "chat"}, completed)
			}
			if record.WorkspaceKey != keys[0] {
				t.Fatal("routing workspace mismatch")
			}
			slices.Sort(keys)
			page, err := c.ModelUsage(t.Context(), localipc.ModelUsageParams{})
			if err != nil || page.Partial || len(page.ModelUsage) != 3 || !slices.Equal(page.WorkspaceKeys, keys) {
				t.Fatalf("model usage = %+v, %v", page, err)
			}
			rows := map[string]localipc.ModelUsageSummary{}
			for _, row := range page.ModelUsage {
				rows[row.Purpose] = row
			}
			chat, role, route := rows["chat"], rows["role"], rows["routing"]
			if chat.ModelID != "wire-main" || chat.ModelRef != "test/main" || chat.Calls != 2 || chat.UsageReportedCalls != 2 || chat.CacheSampleCalls != 2 || chat.CacheSampleReadTokens != 8 || chat.CacheSampleDenominatorTokens != 100 ||
				role.ModelID != "wire-other" || role.ModelRef != "test/other" || role.Calls != 1 || route.ModelID != "wire-main" || route.Calls != 1 || route.UsageReportedCalls != 0 || route.TotalTokens != nil {
				t.Fatalf("usage by purpose = %+v", rows)
			}
			profiles, err := c.ProfileUsage(t.Context(), localipc.ProfileUsageParams{})
			if err != nil || profiles.Partial || len(profiles.Usage) != 1 || profiles.Usage[0].ProfileID != ref.ProfileID || profiles.Usage[0].Calls != 1 || profiles.Usage[0].TotalTokens != 11 {
				t.Fatalf("profile usage = %+v, %v", profiles, err)
			}
			if memory {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				if after := indexFiles(t, config); !maps.Equal(before, after) {
					t.Fatalf("ephemeral files changed: %v -> %v", before, after)
				}
			}
		})
	}
}

func TestModelUsageCurrencyMicros(t *testing.T) {
	key := localipc.ModelUsageKey{ProviderID: "p", ModelRef: "p/m", ModelID: "m", Purpose: "compact"}
	var row localipc.ModelUsageSummary
	for _, cost := range []providerapi.Cost{{Currency: "USD", Micros: 1}, {Currency: "CNY", Micros: 9}, {Currency: "USD", Micros: 2}} {
		sample := modelSample{key: key, usage: providerapi.Usage{Cost: cost}}
		var ok bool
		row, ok = sumModelRows(row, sample.summary())
		if !ok {
			t.Fatal("cannot sum valid costs")
		}
	}
	if row.UsageReportedCalls != 3 || !maps.Equal(row.CostsMicros, map[string]string{"USD": "3", "CNY": "9"}) || row.TotalTokens != nil {
		t.Fatalf("cost-only usage = %+v", row)
	}
}
