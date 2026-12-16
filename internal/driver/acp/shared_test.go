package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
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
	spec := f.spec(h.Ref())
	spec.ResumeHandoff = &driver.ResumePoint{}
	if _, err := f.backend().Resume(t.Context(), h.Ref(), spec); !errors.Is(err, driver.HandoffResumeUnverified) {
		t.Fatal(err)
	}
}
