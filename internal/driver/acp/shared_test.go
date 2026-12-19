package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestACPToolResultOwnership(t *testing.T) {
	s := turnScenario("script")
	s.Updates = []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"1:a","kind":"read","rawInput":{"path":"a"}}`),
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"1:b","kind":"read","rawInput":{"path":"b"}}`),
		json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"1:b","status":"completed","rawOutput":"private"}`),
		json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"1:a","status":"completed"}`),
		json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"1:a","status":"completed"}`),
	}
	f := newFixture(t, s)
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(f.workspace, name), []byte(wireSecret), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := f.open(t, t.Context())
	var events eventLog
	_, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Emit: events.emit, Approve: unexpectedFixtureApproval})
	if err != nil {
		t.Fatal(err)
	}
	var got []driver.ToolEvidence
	for _, e := range events.snapshot() {
		if e.ToolEvidence != nil {
			got = append(got, *e.ToolEvidence)
		}
	}
	if !slices.Equal(got, []driver.ToolEvidence{{Kind: "read", State: "completed", Path: "b"}, {Kind: "read", State: "completed", Path: "a"}}) {
		t.Fatal(got)
	}
	requireTreeClose(t, h)
	if f.backend().Describe().ProgressProof {
		t.Fatal("unverified handoff resume advertised")
	}
}

func TestKimiResumeRequiresMatchingProfile(t *testing.T) {
	dir := t.TempDir()
	providers, err := json.Marshal(map[string]map[string]string{
		"work": {"driver": ID, "acp_profile": "kimi-code", "executable": fixtureBinary},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, providerconfig.Filename), map[string]json.RawMessage{
		"model":    json.RawMessage(`"work/model"`),
		"provider": providers,
	})
	snapshot, err := providerconfig.LoadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := snapshot.OfficialInstance(ID, "work")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDriver(instance, dir, false, Binding{ModelID: testModel})
	p, err := ProfileFor(instance)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.ResumeBinding(opaqueRef, p, false, false); err != nil {
		t.Fatal(err)
	}
	p.Version = "other"
	if _, err = d.ResumeBinding(opaqueRef, p, true, false); !errors.Is(err, driver.BindingMismatch) {
		t.Fatal(err)
	}
	if _, err = d.ResumeBinding(opaqueRef, p, true, true); !errors.Is(err, driver.PermissionUnsupported) {
		t.Fatal(err)
	}
}
