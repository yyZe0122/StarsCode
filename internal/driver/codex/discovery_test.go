package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestOfficialEffortCodexDispatch(t *testing.T) {
	if _, err := Route(t.Context(), agentenv.Launch{}, "exact", "Future.A_2-3", "fixture", promptlang.EN); err != driver.InvalidSelection {
		t.Fatal("unverified routing preference reached startup", err)
	}
	current := true
	rpc := transport{effortPermit: &agentenv.EffortPermit{Verify: func(_, _ string, a agentenv.Account) bool {
		if a.State == "changed" {
			current = false
		}
		return current
	}}}
	for _, event := range []struct {
		params string
		want   error
	}{
		{`{"reason":"workspaceRoutingReady"}`, nil}, {`{}`, driver.InvalidSelection},
	} {
		_, err := rpc.received(rpcRead{message: rpcMessage{Method: "account/updated", Params: json.RawMessage(event.params)}}, true)
		if err != nil || rpc.checkEffort() != event.want {
			t.Fatalf("account change: %s", event.params)
		}
	}
}

func TestOfficialEffortCodexReadOnly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	var owner agentenv.Account
	launch := agentenv.Launch{Path: exe, Dir: home, AuthDir: home, Env: []string{"STARSCODE_TEST_CODEX_QUOTA_HOME=" + home},
		LocalAuth: true, CodexAuthStore: "file", CodexVersion: agentenv.CodexVersion,
		CodexProvider: agentenv.CodexProvider{ID: "openai"}, DiscoveryAccount: &owner}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	models, login, err := DiscoverModels(ctx, launch)
	if err != nil || login != "chatgpt" || owner.Owner == ([32]byte{}) || len(models) != 2 || models[0].ID != "alpha" ||
		models[0].Hidden || models[0].DefaultEffort != "" || !slices.Equal(models[0].Efforts, []string{"Future.A_2-3"}) ||
		models[1].ID != "beta" || !models[1].Hidden {
		t.Fatalf("read-only discovery: %+v %v %v", models, login, err)
	}
	launch.Env = append(launch.Env, "STARSCODE_TEST_ACCOUNT_SWITCH=1")
	if _, err := ReadRateLimits(ctx, launch, func([32]byte) bool { return false }); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("quota query missed a login change", err)
	}
}

func TestOfficialEffortCodexRows(t *testing.T) {
	row := func(id string, hidden bool, def string, levels ...string) providerconfig.Fields {
		values := []any{}
		for _, v := range levels {
			values = append(values, providerconfig.Fields{"reasoningEffort": v})
		}
		return providerconfig.Fields{"id": "not-the-wire-model", "model": id, "hidden": hidden, "supportedReasoningEfforts": values, "defaultReasoningEffort": def}
	}
	tooLong := row("vendor/id", false, "low", "low")
	tooLong["displayName"] = strings.Repeat("a", 257)
	single, err := appendModels(nil, map[string]int{}, []any{tooLong})
	if err != nil || len(single) != 1 || single[0].ID != "vendor/id" || single[0].Name != "" {
		t.Fatalf("expected original ID without oversized display name: %+v %v", single, err)
	}
	index := map[string]int{}
	first, err := appendModels(nil, index, []any{row("vendor/id", true, "hidden", "hidden"), row("other", true, "missing", "low")})
	if err != nil {
		t.Fatal(err)
	}
	levels := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent", "V2.A-b_4"}
	visible := row("vendor/id", false, "medium", append(slices.Clone(levels), "low", "--flag", " x", "foo/bar", "_bad", "")...)
	got, err := appendModels(first, index, []any{visible, visible, row("vendor/id", true, "", "hidden")})
	if err != nil || len(got) != 2 || got[0].ID != "vendor/id" || got[0].Hidden || got[0].DefaultEffort != "medium" ||
		!slices.Equal(got[0].Efforts, levels) || !got[1].Hidden || got[1].DefaultEffort != "" {
		t.Fatalf("wrong paged projection: %+v %v", got, err)
	}
	if _, err := appendModels(got, index, []any{row("vendor/id", false, "", "other")}); err == nil {
		t.Fatal("conflicting duplicate accepted")
	}
	for _, effort := range got[0].Efforts {
		raw, err := json.Marshal(turnStartParams{ThreadID: "test", Effort: effort})
		var fields providerconfig.Fields
		if err != nil || fields.UnmarshalJSON(raw) != nil || fields["effort"] != effort {
			t.Fatalf("turn/start lost %q", effort)
		}
	}
	for n := range 33 {
		levels = append(levels, fmt.Sprintf("e%d", n))
		_, err := appendModels([]agentenv.OfficialModel{}, map[string]int{}, []any{row("id", false, "", levels...)})
		if (err == nil) != (len(levels) <= 32) {
			t.Fatalf("wrong cap at %d", len(levels))
		}
	}
}
