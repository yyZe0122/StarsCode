package antigravity

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func progress(session string, step int64, user, agent string) driver.ResumePoint {
	h := sha256.New()
	fmt.Fprintf(h, "agy-v1\nsession:%d:%s\nstep:%d\nuser:%d:%s\nagent:%d:%s", len(session), session, step, len(user), user, len(agent), agent)
	return driver.ResumePoint{AgyStep: step, AgySHA256: hex.EncodeToString(h.Sum(nil))}
}

// A separate read-only ACP subprocess runs immediately before a handoff
// resume. It shares only the admitted executable, workspace and environment.
func (h *Handle) verifyResume(ctx context.Context) (verified bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if ctx.Err() != nil || !h.point.AntigravityEvidence() || !conversationPattern.MatchString(h.resume) {
		return false
	}
	cmd := exec.Command(h.pending.Path, "acp", "--stdio", "--disable-telemetry", "--include-default-customizations=false")
	cmd.Dir, cmd.Env = h.pending.Dir, h.pending.Env
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return false
	}
	p.ShutdownOnCancel(ctx)
	go io.Copy(io.Discard, p.Stderr)
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		h.cleanup = p.ShutdownContext(cleanup)
		verified = verified && h.cleanup.Scope == proctree.Tree && h.cleanup.Err == nil && ctx.Err() == nil
	}()
	r := replay{input: json.NewEncoder(p.Stdin), output: bufio.NewReaderSize(p.Stdout, maxFrame),
		remaining: maxStream, session: h.resume}
	if !r.verify(cmd.Dir, h.point) || p.Stdin.Close() != nil {
		return false
	}
	// Reject updates after the load/close replies, including partial lines.
	_, err = r.output.ReadByte()
	return err == io.EOF && waitForExit(ctx, p) == nil
}

type replay struct {
	input     *json.Encoder
	output    *bufio.Reader
	remaining int
	frames    int
	session   string
	user      string
	point     driver.ResumePoint
	invalid   bool
}

func (r *replay) verify(cwd string, want driver.ResumePoint) bool {
	init := r.call("initialize", providerconfig.Fields{"protocolVersion": 1, "clientCapabilities": providerconfig.Fields{}})
	caps, _ := init["agentCapabilities"].(providerconfig.Fields)
	sessions, _ := caps["sessionCapabilities"].(providerconfig.Fields)
	_, canClose := sessions["close"].(providerconfig.Fields)
	if init["protocolVersion"] != json.Number("1") || caps["loadSession"] != true || !canClose {
		return false
	}
	loaded := r.call("session/load", providerconfig.Fields{"sessionId": r.session, "cwd": cwd, "mcpServers": []any{}})
	if loaded["sessionId"] != r.session {
		return false
	}
	closed := r.call("session/close", providerconfig.Fields{"sessionId": r.session})
	return closed != nil && len(closed) == 0 && !r.invalid && r.user == "" && r.point == want
}

// Only accept the matching response or, during load, a session/update
// notification. Never service a peer request or send prompt/permission data.
func (r *replay) call(method string, params providerconfig.Fields) providerconfig.Fields {
	var random [4]byte
	rand.Read(random[:])
	id := int64(binary.BigEndian.Uint32(random[:])>>1) + 1
	if r.output.Buffered() != 0 {
		return nil
	}
	// A streaming decoder can reply after consuming the closing brace
	// while our write still waits for the LF. Drain the reply concurrently
	// and require both sides to finish before advancing to the next method.
	written := make(chan error, 1)
	go func() {
		written <- r.input.Encode(providerconfig.Fields{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	}()
	for r.frames < 4096 {
		r.frames++
		line, err := r.output.ReadSlice('\n')
		r.remaining -= len(line)
		var frame providerconfig.Fields
		if err != nil || r.remaining < 0 || frame.UnmarshalJSON(line) != nil || len(frame) != 3 || frame["jsonrpc"] != "2.0" {
			return nil
		}
		if frame["id"] == json.Number(strconv.FormatInt(id, 10)) {
			result, _ := frame["result"].(providerconfig.Fields)
			if result == nil || <-written != nil {
				return nil
			}
			return result
		}
		if method != "session/load" || frame["method"] != "session/update" {
			return nil
		}
		update, _ := frame["params"].(providerconfig.Fields)
		if !r.observe(update) {
			r.invalid = true
		}
	}
	return nil
}

// The CLI replays a text turn as one user chunk and one numbered reply.
// A trailing user, mixed content or a second reply is not a completed pair.
func (r *replay) observe(params providerconfig.Fields) bool {
	update, _ := params["update"].(providerconfig.Fields)
	content, _ := update["content"].(providerconfig.Fields)
	text, _ := content["text"].(string)
	if params["sessionId"] != r.session || len(params) != 2 || len(content) != 2 || content["type"] != "text" || text == "" {
		return false
	}
	switch update["sessionUpdate"] {
	case "user_message_chunk":
		if r.user != "" || len(update) != 2 {
			return false
		}
		r.user = text
	case "agent_message_chunk":
		id, _ := update["messageId"].(string)
		step, err := strconv.ParseInt(strings.TrimPrefix(id, "step-"), 10, 64)
		if r.user == "" || len(update) != 3 || err != nil || step <= r.point.AgyStep || id != "step-"+strconv.FormatInt(step, 10) {
			return false
		}
		r.point = progress(r.session, step, r.user, text)
		r.user = ""
	default:
		return false
	}
	return true
}
