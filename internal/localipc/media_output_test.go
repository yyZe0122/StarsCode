package localipc

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type mediaOutputHost struct {
	taskHistoryTestHost
	chunk func(MediaReadParams) (MediaReadResult, error)
}

func (h *mediaOutputHost) MediaRead(_ context.Context, p MediaReadParams) (MediaReadResult, error) {
	return h.chunk(p)
}

func (h *mediaOutputHost) MediaExport(p MediaExportParams) (MediaExportResult, error) {
	h.calls.Add(1)
	if p.RelativePath == "occupied" {
		return MediaExportResult{}, testRulesDetail{CommandError("export_conflict"), "private/path"}
	}
	return MediaExportResult{p.MediaID, 12, indexOther}, nil
}

func (h *mediaOutputHost) WorkflowStart(p WorkflowStartParams) (StartTurnResult, error) {
	if p.Input == "draw" && !p.MediaOutput {
		return StartTurnResult{}, CommandError("unsupported_command")
	}
	return StartTurnResult{testTree, otherTree}, nil
}

func outputRef() providerapi.MediaRef {
	return providerapi.MediaRef{WorkspaceKey: indexKey, TreeID: testTree, MediaID: otherTree, MIME: "image/webp", Bytes: 12, SHA256: indexOther}
}

func (h *mediaOutputHost) GetInteraction(p InteractionParams) (InteractionResult, error) {
	return InteractionResult{InteractionDetail{InteractionParams: p, RunID: testInstance,
		Lineage: []LineageEntry{{testTree, 1}}, Effects: new(uint8), Summary: "review", Media: []providerapi.MediaRef{outputRef()}}}, nil
}

func TestMediaOutputNegotiation(t *testing.T) {
	h := &mediaOutputHost{}
	s := testServer(t, h, MediaOutput, MediaRead, MediaExport, RootHistory, WorkflowsRun, DiagnosticsLogs)
	for _, hello := range []Hello{
		{1, 6, []string{MediaRead, MediaExport, MediaOutput}}, {1, 7, []string{RootHistory}}, {1, 7, []string{DiagnosticsLogs}},
	} {
		peer, _ := startPeer(t, s, nil)
		c, err := NewClient(peer, hello)
		if err != nil || hello.Minor == 6 && len(c.Negotiated().Capabilities) != 0 {
			t.Fatalf("wrong negotiation: %v", err)
		}
		for method, raw := range map[string]string{
			MediaRead: "null", MediaExport: "[]", methodStartTurn: `{"x":0,"x":1,"output_\u006dodality":null}`,
			RootHistory: `{"include_media":true,"include_media":false}`,
		} {
			sendConfigRaw(t, peer, otherTree, method, raw)
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			sendConfigRaw(t, peer, testInstance, method, raw)
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
		mustPing(t, c)
	}
	if len(s.writes) != 0 {
		t.Fatal("unnegotiated write retained")
	}
	p := workflowStartTarget()
	p.MediaOutput = true
	c, _ := inspectionClient(t, s, WorkflowsRun)
	sendClient(t, c, "text", WorkflowStart, p)
	if _, ok := mustClientRead(t, c).(Result); !ok {
		t.Fatal("plain workflow required media_output")
	}
	p.Input = "draw"
	sendClient(t, c, "denied", WorkflowStart, p)
	mustError(t, mustClientRead(t, c), "denied", "unsupported_command")
	raw := mustEncode(t, Request{testInstance, "forged", WorkflowStart, p})[frameHeaderSize:]
	if _, err := decodeFrame(bytes.Replace(raw, []byte(`"input":`), []byte(`"media_output":true,"input":`), 1)); err == nil {
		t.Fatal("accepted workflow permission from the wire")
	}
	p.MediaOutput = false
	c, _ = inspectionClient(t, s, WorkflowsRun, MediaOutput)
	sendClient(t, c, "draw", WorkflowStart, p)
	if _, ok := mustClientRead(t, c).(Result); !ok {
		t.Fatal("lost workflow permission")
	}
	h.start = func(p StartTurnParams) (StartTurnResult, error) {
		if p.OutputModality != "image" {
			t.Error("lost explicit image request")
		}
		return StartTurnResult{testTree, otherTree}, nil
	}
	turn := StartTurnParams{Workspace: "/w", Input: "draw", OutputModality: "image"}
	sendClient(t, c, "turn", methodStartTurn, turn)
	if _, ok := mustClientRead(t, c).(Result); !ok {
		t.Fatal("output required an unrelated capability")
	}
	turn.OutputModality = ""
	sendClient(t, c, "turn", methodStartTurn, turn)
	mustError(t, mustClientRead(t, c), "turn", "request_id_conflict")
}

func TestMediaReferencesRequireOptIn(t *testing.T) {
	h := &mediaOutputHost{}
	h.root = func(p RootHistoryParams) (RootHistoryResult, error) {
		v := historyRootResult(nil)
		if p.IncludeInput {
			v.RootHistory.Records[0].Input = &HistoryInput{Kind: "user", State: "unrecorded"}
		}
		last := RootHistoryRecord{Seq: 2, At: testAt, RunID: otherTree, Type: "run.finished", State: "completed"}
		if p.IncludeMedia {
			last.Media = new(outputRef())
		}
		v.RootHistory.HeadSeq, v.RootHistory.NextAfterSeq = 2, 2
		v.RootHistory.Records = append(v.RootHistory.Records, last)
		return v, nil
	}
	s := testServer(t, h, RootHistory, TaskHistory, MediaRead, HumanInteractions)
	_, peer := inspectionClient(t, s, RootHistory, MediaRead)
	sendConfigRaw(t, peer, testInstance, RootHistory, `{"workspace":"/w","tree_id":"`+testTree+`","head_seq":"2","include_media":1}`)
	mustError(t, readPeer(t, peer), "", "protocol_error")
	for _, granted := range []bool{false, true} {
		caps := []string{RootHistory, TaskHistory, HumanInteractions}
		if granted {
			caps = append(caps, MediaRead)
		}
		c, _ := inspectionClient(t, s, caps...)
		for _, include := range []bool{false, true} {
			p := RootHistoryParams{Workspace: "/w", TreeID: testTree, HeadSeq: 2, IncludeInput: true, IncludeMedia: include}
			err := c.RootHistory("a", p)
			if include && !granted {
				if err != (Error{RequestID: "a", Code: "unsupported_command"}) {
					t.Fatal("sent unnegotiated history option")
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			page := mustClientRead(t, c).(Result).Value.(RootHistoryResult).RootHistory
			if page.Records[0].Input == nil || (page.Records[1].Media != nil) != include {
				t.Fatal("incorrect history projection")
			}
			page.Records[1].State = "failed"
			if _, err := EncodeFrame(Result{"a", RootHistoryResult{page}}); (err != nil) != include {
				t.Fatal("only successful finishes may carry output")
			}
		}
		p := InteractionParams{testTree, testTree, ApprovalKind, "3"}
		sendClient(t, c, "gate", GetInteraction, p)
		d := mustClientRead(t, c).(Result).Value.(InteractionResult).Interaction
		if d.InteractionParams != p || (len(d.Media) == 1) != granted {
			t.Fatal("approval identity or media visibility changed")
		}
	}
}

func TestMediaReadRangesAndRemoval(t *testing.T) {
	h := &mediaOutputHost{}
	s := testServer(t, h, MediaRead)
	seedAt(t, s, 1)
	c, _ := inspectionClient(t, s, MediaRead)
	const total = MaxMediaReadBytes + 1
	p := MediaReadParams{Workspace: "/w", TreeID: testTree, MediaID: otherTree, Offset: 0, Length: MaxMediaReadBytes}
	h.chunk = func(p MediaReadParams) (MediaReadResult, error) {
		end := min(p.Offset+p.Length, total)
		return MediaReadResult{p.MediaID, "image/webp", total, indexOther, p.Offset, end, end == total, make([]byte, end-p.Offset)}, nil
	}
	for _, offset := range []int{0, total - 1, total} {
		p.Offset = offset
		sendClient(t, c, "read", MediaRead, &p)
		v := mustClientRead(t, c).(Result).Value.(MediaReadResult)
		if v.Offset != offset || len(v.Data) != min(total-offset, p.Length) || v.EOF != (v.NextOffset == total) || len(s.writes) != 0 {
			t.Fatal("wrong range or retained read")
		}
	}
	p.Offset = total - 1
	v, _ := h.chunk(p)
	raw := string(mustEncode(t, Result{"a", v})[frameHeaderSize:])
	limit := raw + strings.Repeat(" ", MaxPayloadBytes-frameHeaderSize-len(raw))
	if _, err := decodeFrame([]byte(limit)); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeFrame([]byte(limit + " ")); err != ErrFrameSize {
		t.Fatal("oversized media frame")
	}
	for _, change := range [][2]string{{"AA==", "AB=="}, {"AA==", "AA"}, {"AA==", "AAAA"}, {`"eof":true`, `"eof":false`}, {`"offset":65536`, `"offset":-1`}} {
		if _, err := decodeFrame([]byte(strings.Replace(raw, change[0], change[1], 1))); err == nil {
			t.Fatal("accepted invalid chunk", change)
		}
	}
	for _, bounds := range [][2]int{{-1, 1}, {0, 0}, {0, 65537}} {
		bad := p
		bad.Offset, bad.Length = bounds[0], bounds[1]
		if _, err := EncodeFrame(Request{testInstance, "a", MediaRead, bad}); err == nil {
			t.Fatal("accepted invalid bounds")
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	h.chunk = func(MediaReadParams) (MediaReadResult, error) {
		close(entered)
		<-release
		return v, nil
	}
	sendClient(t, c, "old", MediaRead, p)
	awaitValue(t, entered)
	moveWhileBlocked(t, s, true)
	seedAt(t, s, 1)
	close(release)
	mustError(t, mustClientRead(t, c), "old", "media_not_found")
}

func TestMediaExportReceipts(t *testing.T) {
	h := &mediaOutputHost{}
	s := testServer(t, h, MediaExport, TurnRules)
	c, _ := inspectionClient(t, s, MediaExport, TurnRules)
	p := MediaExportParams{"/w", testTree, otherTree, "private/art.webp"}
	sendClient(t, c, "save", MediaExport, p)
	v := mustClientRead(t, c).(Result).Value.(MediaExportResult)
	raw := s.writes["save"].bytes
	if v.MediaID != otherTree || len(raw) > maxReceiptBytes || bytes.Contains(raw, []byte("private")) {
		t.Fatal("unsafe export receipt")
	}
	large := append(bytes.Clone(raw[frameHeaderSize:]), bytes.Repeat([]byte(" "), maxReceiptBytes-len(raw)+1)...)
	if _, err := decodeFrame(large); err != ErrFrameSize {
		t.Fatal("oversized export receipt")
	}
	p.RelativePath = "occupied"
	sendClient(t, c, "save", MediaExport, p)
	mustError(t, mustClientRead(t, c), "save", "request_id_conflict")
	sendClient(t, c, "conflict", MediaExport, p)
	mustError(t, mustClientRead(t, c), "conflict", "export_conflict")
	if s.writes["conflict"].detailedBytes != nil || h.calls.Load() != 2 {
		t.Fatal("retained a path or duplicated an export")
	}
}
