package localipc

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestMediaVideoWire(t *testing.T) {
	p := MediaUploadChunkParams{Workspace: "/w", UploadID: testTree, Data: make([]byte, MaxMediaUploadChunkBytes)}
	raw := mustEncode(t, Request{testInstance, "a", MediaUploadChunk, p})
	atLimit := append(raw[frameHeaderSize:], bytes.Repeat([]byte(" "), MaxPayloadBytes-len(raw))...)
	if f, err := decodeFrame(atLimit); err != nil || !bytes.Equal(f.(Request).Params.(MediaUploadChunkParams).Data, p.Data) {
		t.Fatal("maximum chunk or frame rejected", err)
	}
	if _, err := decodeFrame(append(atLimit, ' ')); err != ErrFrameSize {
		t.Fatal("ignored frame header")
	}
	const prefix = `{"workspace":"/w","upload_id":"` + testTree + `","offset":0,"data_b64":"`
	for _, bad := range []string{"", "AB==", "AA", `AA\n==`, "_w==", `AA==","offset":0,"x":"`, base64.StdEncoding.EncodeToString(append(p.Data, 0))} {
		if _, err := decodeFrame(logsRequestPayload(testInstance, MediaUploadChunk, prefix+bad+`"}`)); err == nil {
			t.Fatal("accepted invalid upload chunk")
		}
	}
	stat := MediaStatResult{WorkspaceKey: indexKey, State: "staged", MediaID: testTree, MIME: "video/mp4",
		Bytes: providerapi.MaxVideoBytes, SHA256: indexOther, DurationMS: providerapi.MaxVideoDurationMS}
	if got := mustRead(t, bytes.NewReader(mustEncode(t, Result{"a", stat}))).(Result).Value; got != stat {
		t.Fatal("lost video metadata")
	}
	stat.DurationMS = 0
	if _, err := EncodeFrame(Result{"a", stat}); err == nil {
		t.Fatal("accepted video without duration")
	}
}

type videoGateHost struct {
	mediaTestHost
	mediaVideoHost
}

func (h *videoGateHost) MediaUploadChunk(p MediaUploadChunkParams) (MediaUploadChunkResult, error) {
	h.calls.Add(1)
	return MediaUploadChunkResult{NextOffset: p.Offset + len(p.Data)}, nil
}

func TestMediaVideoGatesAndReceipts(t *testing.T) {
	h := &videoGateHost{}
	h.start = func(p StartTurnParams) (StartTurnResult, error) {
		if !p.VideoInput {
			return StartTurnResult{}, CommandError("unsupported_command")
		}
		return StartTurnResult{testTree, otherTree}, nil
	}
	s := testServer(t, h, GroupCore, GroupMedia)
	weak, peer := inspectionClient(t, s, GroupCore)
	for _, method := range []string{MediaUploadBegin, MediaUploadChunk, MediaUploadCommit} {
		sendConfigRaw(t, peer, otherTree, method, "null")
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, method, "null")
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
	}
	turn := StartTurnParams{Workspace: "/w", Attachments: &[1]MediaAttachment{{otherTree}}, VideoInput: true}
	if err := weak.Send("forged", methodStartTurn, turn); err != (Error{RequestID: "forged", Code: "unsupported_command"}) {
		t.Fatal(err)
	}
	writePeer(t, peer, mustEncode(t, Request{testInstance, "forged", methodStartTurn, turn}))
	mustError(t, mustClientRead(t, weak), "forged", "unsupported_command")
	c, _ := inspectionClient(t, s, GroupCore, GroupMedia)
	turn.VideoInput = false
	for id, params := range map[string]StartTurnParams{
		"start": turn, "follow": {Workspace: "/w", SessionID: new(testTree), Input: "again"},
	} {
		sendClient(t, c, id, methodStartTurn, params)
		if _, ok := mustClientRead(t, c).(Result); !ok {
			t.Fatal("missing negotiated permission")
		}
		writePeer(t, peer, mustEncode(t, Request{testInstance, id, methodStartTurn, params}))
		mustError(t, mustClientRead(t, weak), id, "unsupported_command")
	}
	p := MediaUploadChunkParams{Workspace: "/w", UploadID: testTree, Data: []byte("private")}
	sendClient(t, c, "chunk", MediaUploadChunk, p)
	if mustClientRead(t, c) != (Result{"chunk", MediaUploadChunkResult{NextOffset: 7}}) {
		t.Fatal("unexpected progress")
	}
	p.Data[0]++
	sendClient(t, c, "chunk", MediaUploadChunk, p)
	mustError(t, mustClientRead(t, c), "chunk", "request_id_conflict")
	if r := storedWrite(t, s, "chunk"); h.calls.Load() != 3 || r.detailedBytes != nil || bytes.Contains(r.bytes, []byte("cHJpdmF0ZQ==")) {
		t.Fatal("unexpected execution or retained data")
	}
}
