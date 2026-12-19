package localipc

import (
	"fmt"
	"strings"
	"testing"
)

type modelRuleHostFixture struct{ fakeHost }

func (h *modelRuleHostFixture) ModelRuleGet(ModelRuleTarget) (ModelRuleGetResult, error) {
	h.calls.Add(1)
	return ModelRuleGetResult{}, CommandError("rules_error")
}
func (h *modelRuleHostFixture) ModelRulePreview(ModelRuleDraft) (ModelRulePreviewResult, error) {
	h.calls.Add(1)
	return ModelRulePreviewResult{}, CommandError("rules_error")
}
func (h *modelRuleHostFixture) ModelRuleSave(ModelRuleSaveParams) (ModelRuleSaveResult, error) {
	h.calls.Add(1)
	return ModelRuleSaveResult{}, CommandError("rules_error")
}

func TestModelRuleRequiresNegotiationAndTypedTarget(t *testing.T) {
	host := &modelRuleHostFixture{}
	s := testServer(t, host, GroupProfiles)
	for _, hello := range []Hello{{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}}} {
		peer, _ := startPeer(t, s, nil)
		client, err := NewClient(peer, hello)
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{ModelRuleGet, ModelRulePreview, ModelRuleSave} {
			if err := client.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
				t.Fatalf("negotiation: %v", err)
			}
			sendConfigRaw(t, peer, testInstance, method, "null")
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
	}
	version := strings.Repeat("a", 64)
	for _, tc := range []struct{ method, raw string }{
		{ModelRuleGet, `{"scope":"global","model":"router/chat","path":"file"}`},
		{ModelRuleGet, `{"scope":"project","model":"router/chat"}`},
		{ModelRuleGet, `{"scope":"workspace","model":"router/chat","workspace":"x"}`},
		{ModelRuleGet, `{"scope":"global","model":"router/chat","alias":"rule-other"}`},
		{ModelRuleGet, `{"scope":"global","model":"router/chat","model":"router/Chat"}`},
		{ModelRulePreview, fmt.Sprintf(`{"target":{"scope":"global","model":"router/chat"},"expected_revision":%q,"text":"\ud800"}`, version)},
		{ModelRuleSave, fmt.Sprintf(`{"draft":{"target":{"scope":"global","model":"router/chat"},"expected_revision":%q,"text":""}}`, version)},
	} {
		peer, _ := startPeer(t, s, nil)
		if _, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupProfiles}}); err != nil {
			t.Fatal(err)
		}
		sendConfigRaw(t, peer, testInstance, tc.method, tc.raw)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	peer, _ := startPeer(t, s, nil)
	client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupProfiles}})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Send("a", ModelRulePreview, (*ModelRuleDraft)(nil)); err == nil {
		t.Fatal("nil draft sent")
	}
	sendConfigRaw(t, peer, testInstance, ModelRulePreview, fmt.Sprintf(`{"target":{"scope":"global","model":"router/chat","workspace":"x"},"expected_revision":%q,"text":"","profile_ref":{"profile_id":"review","scope":"global","revision":%q}}`, version, version))
	mustError(t, readPeer(t, peer), "a", "rules_error")
	if host.calls.Load() != 1 || len(s.writes) != 0 {
		t.Fatal("profile rule did not reach preview exactly once")
	}
}
