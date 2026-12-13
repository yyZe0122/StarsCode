package localipc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const mediaPNG = "\x89PNG\r\n\x1a\n"

type mediaTestHost struct {
	profileUseTestHost
	failure error
}

func (h *mediaTestHost) MediaUpload(p MediaUploadParams) (MediaUploadResult, error) {
	h.calls.Add(1)
	sum := sha256.Sum256(p.Data)
	return MediaUploadResult{otherTree, p.MIME, len(p.Data), hex.EncodeToString(sum[:])}, h.failure
}

func (h *mediaTestHost) MediaStat(_ context.Context, p MediaStatParams) (MediaStatResult, error) {
	h.calls.Add(1)
	return MediaStatResult{
		WorkspaceKey: indexKey, TreeID: p.TreeID, State: "staged", MediaID: p.MediaID,
		MIME: "image/png", Bytes: 8, SHA256: indexOther,
	}, h.failure
}

func (h *mediaTestHost) WorkflowStart(p WorkflowStartParams) (StartTurnResult, error) {
	h.calls.Add(1)
	if p.SeedAttachment == nil || *p.SeedAttachment != (SeedAttachment{"photo", otherTree}) {
		return StartTurnResult{}, CommandError("invalid_input")
	}
	return StartTurnResult{testTree, otherTree}, h.failure
}

func TestMediaGatesBeforeParameters(t *testing.T) {
	if _, err := NewServer(testInstance, []string{MediaAttachments}, &fakeHost{}); err == nil {
		t.Fatal("advertised media without a host")
	}
	h := &mediaTestHost{}
	s := testServer(t, h, MediaAttachments, WorkflowsRun, DiagnosticsLogs, TurnSelection, AgentProfilesUse)
	for _, tc := range []struct {
		minor          uint32
		caps           []string
		method, params string
	}{
		{6, []string{MediaAttachments}, MediaUpload, "null"},
		{7, []string{DiagnosticsLogs}, MediaStat, "[]"},
		{7, nil, MediaUpload, `{"data_b64":false,"data_b64":0}`},
		{7, nil, methodStartTurn, `{"input":1,"input":2,"\u0061ttachments":null}`},
		{7, []string{MediaAttachments}, methodStartTurn, `{"attachments":0,"profile_ref":null}`},
		{7, []string{MediaAttachments}, methodStartTurn, `{"attachments":0,"model":null}`},
		{7, []string{MediaAttachments}, WorkflowStart, `{"seed_attachment":null}`},
		{7, []string{WorkflowsRun}, WorkflowStart, `{"x":0,"x":1,"seed_attachment":null}`},
	} {
		peer, _ := startPeer(t, s, nil)
		c, err := NewClient(peer, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.caps})
		if err != nil || tc.minor == 6 && slices.Contains(c.Negotiated().Capabilities, MediaAttachments) {
			t.Fatalf("media negotiation: %v", err)
		}
		sendConfigRaw(t, peer, otherTree, tc.method, tc.params)
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, tc.method, tc.params)
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
		mustPing(t, c)
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("unnegotiated request reached host or receipt table")
	}
}

func TestMediaStrictWire(t *testing.T) {
	data := make([]byte, providerapi.MaxImageBytes)
	copy(data, mediaPNG)
	raw := mustEncode(t, Request{testInstance, "a", MediaUpload, MediaUploadParams{"/work", "", "image/png", data}})
	if got := mustRead(t, bytes.NewReader(raw)).(Request).Params.(MediaUploadParams); !bytes.Equal(got.Data, data) {
		t.Fatal("image at limit changed")
	}
	const prefix = `{"workspace":"/w","mime":"image/png","data_b64":"`
	for _, invalid := range []string{"iVBORw0KGgp=", "iVBORw0KGgo", `iVBORw0K\nGgo=`, "/9j/", "data:image/png;base64,iVBORw0KGgo=",
		base64.StdEncoding.EncodeToString(append(data, 0)), base64.StdEncoding.EncodeToString(append(data, 0, 0))} {
		if _, err := decodeFrame(logsRequestPayload(testInstance, MediaUpload, prefix+invalid+`"}`)); err == nil {
			t.Fatal("accepted noncanonical, oversized or mismatched image")
		}
	}
	const item = `{"media_id":"` + otherTree + `"}`
	for _, bad := range []string{`[]`, `null`, `[` + item + `,` + item + `]`, `[{"media_id":"` + otherTree + `","path":"/x"}]`,
		`[` + item + `],"handoff":{}`, `[` + item + `],"seed_attachment":{}`} {
		if _, err := decodeFrame(logsRequestPayload(testInstance, methodStartTurn, `{"workspace":"/w","input":"","attachments":`+bad+`}`)); err == nil {
			t.Fatal("accepted malformed or conflicting attachment")
		}
	}
}

func TestMediaReceiptsAndMetadata(t *testing.T) {
	h := &mediaTestHost{}
	caps := []string{MediaAttachments, WorkflowsRun, TurnRules, TurnSelection, AgentProfilesUse}
	s := testServer(t, h, caps...)
	p := MediaUploadParams{Workspace: "/work", MIME: "image/png", Data: []byte(mediaPNG)}
	for range 2 {
		c, _ := inspectionClient(t, s, caps...)
		sendClient(t, c, "image", MediaUpload, &p)
		if mustClientRead(t, c).(Result).Value.(MediaUploadResult).MediaID != otherTree {
			t.Fatal("upload ID changed")
		}
	}
	c, _ := inspectionClient(t, s, caps...)
	p.Data = append(p.Data, 1)
	sendClient(t, c, "image", MediaUpload, p)
	mustError(t, mustClientRead(t, c), "image", "request_id_conflict")
	r := s.writes["image"]
	if h.calls.Load() != 1 || len(r.bytes) > maxReceiptBytes || r.detailedBytes != nil || bytes.Contains(r.bytes, []byte("iVBORw0K")) {
		t.Fatal("duplicated upload or leaked payload")
	}
	atLimit := append(bytes.Clone(r.bytes[frameHeaderSize:]), bytes.Repeat([]byte(" "), maxReceiptBytes-len(r.bytes))...)
	if _, err := decodeFrame(atLimit); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeFrame(append(atLimit, ' ')); err != ErrFrameSize {
		t.Fatal("accepted an upload receipt over 1 KiB including header")
	}
	sendClient(t, c, "stat", MediaStat, MediaStatParams{Workspace: "/work", MediaID: otherTree})
	if mustClientRead(t, c).(Result).Value.(MediaStatResult).State != "staged" || len(s.writes) != 1 {
		t.Fatal("stat lost metadata or registered a write")
	}
	h.start = func(p StartTurnParams) (StartTurnResult, error) {
		if p.Input != "" || p.Attachments == nil || p.Attachments[0].MediaID != otherTree {
			t.Error("lost image-only input")
		}
		return StartTurnResult{testTree, otherTree}, h.failure
	}
	turn := StartTurnParams{Workspace: "/work", Attachments: &[1]MediaAttachment{{otherTree}}}
	sendClient(t, c, "turn", methodStartTurn, turn)
	if got := mustClientRead(t, c); got != (Result{"turn", StartTurnResult{testTree, otherTree}}) {
		t.Fatal("image-only turn failed")
	}
	h.failure = testRulesDetail{CommandError("media_not_found"), "data:image/png;base64,iVBORw0KGgo="}
	turn.ProfileRef = new(preflightParams().Ref)
	seed := workflowStartTarget()
	seed.SeedAttachment = &SeedAttachment{"photo", otherTree}
	for method, params := range map[string]any{methodStartTurn: turn, WorkflowStart: seed, MediaUpload: p} {
		sendClient(t, c, method, method, params)
		mustError(t, mustClientRead(t, c), method, "media_not_found")
		if s.writes[method].detailedBytes != nil {
			t.Fatal("private host detail retained")
		}
	}
}
