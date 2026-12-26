package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// OpenWorkflowMedia uses the authenticated dial-only endpoint of the main
// connection. It never replaces that connection or retries commands. The
// caller owns the returned connection, including while a preview is visible.
func (c *Client) OpenWorkflowMedia(ctx context.Context, dial Redial, method string, receipt bool) (*Client, error) {
	ack := c.Negotiated()
	unsupported := localipc.Error{Code: localipc.CodeUnsupportedCommand}
	if dial == nil || c.Disconnected() || ack.Mode != localipc.ModePersistent || !ack.Supports(localipc.GroupWorkflows) {
		return nil, unsupported
	}
	groups := []string{localipc.GroupMedia}
	if receipt || method == localipc.GetInteraction {
		if !ack.Supports(localipc.GroupCore) {
			return nil, unsupported
		}
		groups = append(groups, localipc.GroupCore)
	}
	switch method {
	case localipc.WorkflowStart:
		groups = append(groups, localipc.GroupWorkflows)
		// Match the candidate access used by the original preflight.
		if ack.Supports(localipc.GroupProfiles) {
			groups = append(groups, localipc.GroupProfiles)
		}
	case localipc.GetInteraction:
		groups = append(groups, localipc.GroupWorkflows)
	case localipc.MediaUpload, localipc.MediaUploadBegin, localipc.MediaUploadChunk, localipc.MediaUploadCommit, localipc.MediaExport:
		if !receipt {
			return nil, unsupported
		}
	default:
		return nil, unsupported
	}
	conn, err := dial(ctx)
	if err != nil {
		return nil, inspectionError(err)
	}
	next, err := open(c.ctx, ctx, conn, Handshake{Capabilities: groups}, nil)
	if err != nil {
		return nil, inspectionError(err)
	}
	got := next.Negotiated()
	if c.Disconnected() || got.Mode != ack.Mode || got.InstanceID != ack.InstanceID {
		_ = next.Close()
		return nil, localipc.Error{Code: localipc.CodeInstanceChanged}
	}
	return next, nil
}

// Done closes on transport loss as well as explicit closure.
func (c *Client) Done() <-chan struct{} { return c.done }

// WorkflowMediaWrite is one upload step or export. Keep the expected reply
// for receipt lookup, but drop the bytes and path as soon as dispatch begins.
type WorkflowMediaWrite struct {
	client *Client
	key    localipc.GetCommandReceiptParams
	params any
	sent   atomic.Bool
	want   localipc.MediaUploadResult
	upload string
	next   int
}

func (a *WorkflowMediaWrite) Key() localipc.GetCommandReceiptParams { return a.key }

// expected pins the original metadata for video commit and image export.
func (c *Client) PrepareWorkflowMedia(params any, expected localipc.MediaUploadResult) (*WorkflowMediaWrite, error) {
	ack := c.Negotiated()
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, RequestID: newID()}
	a := &WorkflowMediaWrite{client: c, want: expected}
	switch p := params.(type) {
	case localipc.MediaUploadParams:
		if len(p.Data) > providerapi.MaxImageBytes {
			return nil, localipc.Error{Code: localipc.CodeInvalidMedia}
		}
		key.Method = localipc.MediaUpload
		p.Data = bytes.Clone(p.Data)
		params = p
		a.want = localipc.MediaUploadResult{MIME: p.MIME, Bytes: len(p.Data), SHA256: fmt.Sprintf("%x", sha256.Sum256(p.Data))}
	case localipc.MediaUploadBeginParams:
		key.Method = localipc.MediaUploadBegin
	case localipc.MediaUploadChunkParams:
		if len(p.Data) > localipc.MaxMediaUploadChunkBytes {
			return nil, localipc.Error{Code: localipc.CodeInvalidMedia}
		}
		key.Method, a.next = localipc.MediaUploadChunk, p.Offset+len(p.Data)
		p.Data = bytes.Clone(p.Data)
		params = p
	case localipc.MediaUploadCommitParams:
		key.Method, a.upload = localipc.MediaUploadCommit, p.UploadID
	case localipc.MediaExportParams:
		key.Method = localipc.MediaExport
		if expected.MediaID != p.MediaID || expected.MIME != "image/webp" || !ack.Allows(localipc.GetInteraction) {
			return nil, localipc.Error{Code: localipc.CodeInvalidMedia}
		}
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if ack.Mode != localipc.ModePersistent || !ack.Allows(localipc.WorkflowView) || !ack.Allows(key.Method) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if _, err := localipc.EncodeFrame(localipc.Request{InstanceID: key.OriginInstance, Method: key.Method, RequestID: key.RequestID, Params: params}); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	a.key, a.params = key, params
	return a, nil
}

// WriteOnce returns an upload ID on begin, a media ID on publication and
// no ID for a chunk or export. A failed exchange never causes a second send.
func (a *WorkflowMediaWrite) WriteOnce(ctx context.Context) (string, error) {
	if !a.sent.CompareAndSwap(false, true) {
		return a.outcome(nil)
	}
	p := a.params
	a.params = nil
	reply := a.client.exchange(ctx, a.key.RequestID, a.key.Method, p)
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return "", localipc.Error{RequestID: a.key.RequestID, Code: localipc.CodeCancelled}
	}
	return a.outcome(reply.frame)
}

func (c *Client) CheckWorkflowMedia(ctx context.Context, a *WorkflowMediaWrite) error {
	ack := c.Negotiated()
	var frame localipc.Frame
	if a.sent.Load() && ack.Mode == localipc.ModePersistent && ack.Allows(a.key.Method) && ack.Allows(localipc.GetCommandReceipt) {
		frame = c.receiptFrame(ctx, a.key)
	}
	_, err := a.outcome(frame)
	return err
}

func (a *WorkflowMediaWrite) outcome(frame localipc.Frame) (string, error) {
	method, id := a.key.Method, a.key.RequestID
	if f, ok := frame.(localipc.Error); ok && f.RequestID == id && !uncertainHandoff(f.Code) &&
		f.Code != localipc.CodeCommandFailed && slices.Contains(localipc.Methods[method].Errors, f.Code) {
		return "", localipc.Error{RequestID: id, Code: f.Code}
	}
	if f, ok := frame.(localipc.Result); ok && f.RequestID == id {
		switch v := f.Value.(type) {
		case localipc.MediaUploadBeginResult:
			if method == localipc.MediaUploadBegin && v.NextOffset == 0 {
				return v.UploadID, nil
			}
		case localipc.MediaUploadChunkResult:
			if method == localipc.MediaUploadChunk && v.NextOffset == a.next {
				return "", nil
			}
		case localipc.MediaUploadResult:
			if method == localipc.MediaUpload && v.MIME == a.want.MIME && v.Bytes == a.want.Bytes && v.SHA256 == a.want.SHA256 {
				return v.MediaID, nil
			}
		case localipc.MediaUploadCommitResult:
			if method == localipc.MediaUploadCommit && v.UploadID == "" && v.MediaID != a.upload && v.DurationMS > 0 &&
				v.MIME == a.want.MIME && v.Bytes == a.want.Bytes && v.SHA256 == a.want.SHA256 {
				return v.MediaID, nil
			}
		case localipc.MediaExportResult:
			if method == localipc.MediaExport && v.MediaID == a.want.MediaID && v.Bytes == a.want.Bytes && v.SHA256 == a.want.SHA256 {
				return "", nil
			}
		}
	}
	return "", localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
}
