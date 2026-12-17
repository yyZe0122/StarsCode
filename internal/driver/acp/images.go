package acp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A local allocation limit for the fully encoded request. No other ACP
// request, response, or ordinary inbound message inherits this allowance.
const maxImageRequestBytes = 32 << 20

type imagePrompt struct {
	id   int64
	wire []byte
}

func validImage(ref providerapi.MediaRef, data []byte) bool {
	if len(data) != ref.Bytes || providerapi.ValidateInputImage(ref.MIME, data) != nil {
		return false
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]) == ref.SHA256
}

func encodeImagePrompt(ctx context.Context, request rpcRequest, input string, opts driver.TurnOptions) ([]byte, error) {
	// Encode the complete envelope and optional text using the ordinary JSON
	// encoder. The MIME allowlist and base64 alphabet need no JSON escaping.
	if input == "" {
		request.Params = struct {
			SessionID string      `json:"sessionId"`
			Prompt    []textBlock `json:"prompt"`
		}{request.Params.(promptParams).SessionID, []textBlock{}}
	}
	envelope, err := encodeFrame(request, maxProtocolLine)
	if err != nil {
		return nil, err
	}
	const tail = "]}}\n"
	if !bytes.HasSuffix(envelope, []byte(tail)) {
		return nil, errStdin
	}
	const start = `{"type":"image","mimeType":"`
	const middle = `","data":"`
	const end = `"}`
	total := len(envelope)
	seen := make(map[string]bool)
	for i, ref := range opts.Attachments {
		if ref.Validate() != nil || ref.IsVideo() || seen[ref.MediaID] {
			return nil, fmt.Errorf("invalid ACP input image %d", i+1)
		}
		seen[ref.MediaID] = true
		if i != 0 || input != "" {
			total++
		}
		total += len(start) + len(ref.MIME) + len(middle) + base64.StdEncoding.EncodedLen(ref.Bytes) + len(end)
		if total > maxImageRequestBytes {
			return nil, fmt.Errorf("ACP input image %d exceeds the %d MiB request budget", i+1, maxImageRequestBytes>>20)
		}
	}
	wire := make([]byte, 0, total)
	wire = append(wire, envelope[:len(envelope)-len(tail)]...)
	for i, ref := range opts.Attachments {
		if err := contextError(ctx); err != nil {
			return nil, err
		}
		data, err := opts.ReadMedia(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("cannot read ACP input image %d: %w", i+1, err)
		}
		if !validImage(ref, data) {
			return nil, fmt.Errorf("ACP input image %d failed verification", i+1)
		}
		if i != 0 || input != "" {
			wire = append(wire, ',')
		}
		wire = append(wire, start...)
		wire = append(wire, ref.MIME...)
		wire = append(wire, middle...)
		wire = base64.StdEncoding.AppendEncode(wire, data)
		wire = append(wire, end...)
	}
	wire = append(wire, tail...)
	if len(wire) != total || len(wire) > maxImageRequestBytes {
		return nil, errors.New("invalid encoded ACP image request size")
	}
	return wire, nil
}

// While the image prompt is active allow just the largest possible echo
// plus the ordinary metadata budget. The receiver still verifies the entire
// frame, including the session, block type, image length and digest.
func (r *userReplay) readImageEcho(reader *bufio.Reader, first []byte) ([]byte, error) {
	largest := 0
	for _, ref := range r.images {
		largest = max(largest, ref.Bytes)
	}
	limit := maxProtocolLine + base64.StdEncoding.EncodedLen(largest) + 2
	line := bytes.Clone(first)
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > limit {
			return nil, bufio.ErrBufferFull
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}

func decodeImageBlock(content map[string]json.RawMessage) (string, []byte, bool) {
	mime, ok := readString(content["mimeType"])
	raw := content["data"]
	if !ok || !providerapi.IsImageMIME(mime) || !hasToken(raw, '"') || len(raw) > base64.StdEncoding.EncodedLen(providerapi.MaxInputImageBytes)+2 {
		return "", nil, false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(string(raw[1 : len(raw)-1]))
	return mime, data, err == nil && len(raw)-2 == base64.StdEncoding.EncodedLen(len(data))
}

// Only session/load can discard a historical image without a current
// attachment. Verify inline bytes locally, never resolve a URI or read media.
func validHistoryImage(content map[string]json.RawMessage) bool {
	mime, data, ok := decodeImageBlock(content)
	return ok && providerapi.ValidateInputImage(mime, data) == nil
}

func matchesImage(content map[string]json.RawMessage, refs []providerapi.MediaRef) bool {
	mime, data, ok := decodeImageBlock(content)
	if !ok {
		return false
	}
	for _, ref := range refs {
		if mime == ref.MIME && validImage(ref, data) {
			return true
		}
	}
	return false
}
