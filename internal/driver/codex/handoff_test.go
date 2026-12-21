package codex

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type handoffWriter struct{ bytes.Buffer }

func (*handoffWriter) Close() error { return nil }

func TestCodexHandoffLine(t *testing.T) {
	h, err := driver.NewHandoff(strings.Repeat("<", 2<<20) + strings.Repeat("x", 3<<20))
	if err != nil {
		t.Fatal(err)
	}
	input := h.UserMessage(strings.Repeat("q", 1<<20))
	start := turnStartParams{ThreadID: "thread", Input: [1]inputText{{Type: "text", Text: input}}}
	stdin := new(handoffWriter)
	rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: stdin}, writeSlot: make(chan struct{}, 1)}
	if _, err := rpc.beginSend(t.Context(), rpcRequest{ID: 1, Method: "turn/start", Params: start}, false); err == nil {
		t.Fatal("oversized ordinary turn accepted")
	}
	start.handoff = true
	if err := rpc.send(t.Context(), rpcRequest{ID: 2, Method: "turn/start", Params: start}, false); err != nil {
		t.Fatal(err)
	}
	if stdin.Len() <= 13<<20 || stdin.Len() > driver.MaxHandoffLineBytes || stdin.Bytes()[stdin.Len()-1] != '\n' ||
		rpc.handoff.Load().requestID != "2" {
		t.Fatal("handoff line or attribution", stdin.Len())
	}
}

func TestCodexLargeHandoffEcho(t *testing.T) {
	input := strings.Repeat("x", maxRPCLine) + "�"
	start := turnStartParams{ThreadID: "thread", requestID: "8", handoff: true, Input: [1]inputText{{Type: "text", Text: input}}}
	item := `{"type":"userMessage","content":[{"type":"text","text":"` + input + `"}]}`
	notice := `{"method":"item/started","params":{"threadId":"thread","turnId":"turn","item":` + item + `}}`
	reply := `{"id":8,"result":{"threadId":"thread","turn":{"id":"turn","status":"inProgress","items":[` + item + `]}}}`
	warning := `{"method":"configWarning","params":{"summary":"ignored key"}}`
	atLimit := warning + strings.Repeat(" ", maxRPCLine-len(warning)-1)
	for _, tc := range []struct {
		line string
		ok   bool
	}{
		{notice, true}, {reply, true},
		{warning + "\n" + reply, true},
		{atLimit + "\n" + notice, true},
		{atLimit + " \n" + reply, false},
		{strings.Replace(reply, `"id":8`, `"id":"8"`, 1), false},
		{strings.Replace(reply, `"thread"`, `"other"`, 1), false},
		{strings.Replace(notice, `"turn"`, `""`, 1), false},
		{strings.Replace(notice, "userMessage", "agentMessage", 1), false},
		{strings.Replace(notice, "�", "!", 1), false},
		{strings.Replace(notice, "�", `\ud800`, 1), false},
		{notice + strings.Repeat(" ", maxRPCLine), false},
	} {
		rpc := transport{
			process:  &proctree.InteractiveProcess{Stdout: io.NopCloser(strings.NewReader(tc.line + "\n"))},
			incoming: make(chan rpcRead, 2), stdoutEnd: make(chan struct{}),
		}
		rpc.handoff.Store(&start)
		rpc.readStdout()
		got, ok := <-rpc.incoming
		if !ok || len(rpc.incoming) != 0 || (got.err == nil) != tc.ok || got.message.size() > 256 {
			t.Fatalf("echo %.60s: err=%v, queued %d bytes", tc.line, got.err, got.message.size())
		}
		if !tc.ok {
			if f := providerapi.FailureOf(got.err); f == nil || f.Code != "protocol_invalid" {
				t.Fatalf("expected protocol failure for %.60s, got %v", tc.line, got.err)
			}
		}
		if tc.ok && got.message.Method != "" {
			pending := []rpcMessage{got.message}
			if !handoffNoticesMatch(pending, turnRef{"thread", "turn"}) || handoffNoticesMatch(pending, turnRef{"thread", "other"}) {
				t.Fatal("lost early turn ownership")
			}
		}
		if tc.ok && got.message.Method == "" {
			var out struct{ Turn turnState }
			if json.Unmarshal(got.message.Result, &out) != nil || out.Turn != (turnState{"turn", "inProgress"}) {
				t.Fatal("lost start response")
			}
		}
	}
}
