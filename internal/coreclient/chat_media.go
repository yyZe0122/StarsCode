package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// OpenChatMedia is for a user-authorized ordinary operation. Keep the main
// client's candidate and continuity grants, never ask for workflow access.
// The caller owns the connection. It has no write recovery transport.
func (c *Client) OpenChatMedia(ctx context.Context, dial Redial) (*Client, error) {
	h := c.Negotiated()
	if dial == nil || c.Disconnected() || h.Mode != localipc.ModePersistent || !h.Supports(localipc.GroupCore) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	groups := []string{localipc.GroupCore, localipc.GroupMedia}
	if h.Supports(localipc.GroupProfiles) {
		groups = append(groups, localipc.GroupProfiles)
	}
	conn, err := dial(ctx)
	if err != nil {
		return nil, inspectionError(err)
	}
	// Closing the owner also revokes a dial result that the UI hasn't
	// consumed yet. The request deadline only bounds the handshake.
	next, err := open(c.discarded, ctx, conn, Handshake{
		Capabilities: groups, NegotiateHandoff: c.handoff, NegotiateToolCalls: c.toolCalls,
	}, nil)
	if err != nil {
		return nil, inspectionError(err)
	}
	got := next.Negotiated()
	if c.Disconnected() || got.InstanceID != h.InstanceID || got.Mode != h.Mode ||
		next.handoff != c.handoff || next.toolCalls != c.toolCalls {
		_ = next.Close()
		return nil, localipc.Error{Code: localipc.CodeInstanceChanged}
	}
	return next, nil
}

// Each receipt describes just one upload step or export, with no path,
// content or client. An upload ID alone is not a staged attachment.
type ChatMediaReceipt struct {
	AgentControlReceipt
	want     localipc.MediaUploadResult
	uploadID string
	next     int
}

type ChatMediaAttempt struct {
	write   *AgentControlAttempt
	receipt ChatMediaReceipt
}

func (a *ChatMediaAttempt) Receipt() ChatMediaReceipt { return a.receipt }

type ChatMediaResult struct {
	UploadID, MediaID string
	NextOffset        int
	DurationMS        int64
}

func (c *Client) PrepareChatMedia(params any, want localipc.MediaUploadResult) (*ChatMediaAttempt, error) {
	h := c.Negotiated()
	invalid := localipc.Error{Code: localipc.CodeInvalidMedia}
	r := ChatMediaReceipt{want: want}
	r.mode, r.media = h.Mode, true
	r.key = localipc.GetCommandReceiptParams{OriginInstance: h.InstanceID, RequestID: newID()}
	mime := want.MIME
	if (providerapi.MediaRef{MIME: mime}).IsVideo() {
		mime = "" // Video continuations omit MIME. Image continuations require it.
	}
	switch p := params.(type) {
	case localipc.MediaUploadParams:
		if p.MIME != mime || providerapi.ValidateImage(mime, p.Data) != nil || len(p.Data) != want.Bytes ||
			fmt.Sprintf("%x", sha256.Sum256(p.Data)) != want.SHA256 {
			return nil, invalid
		}
		p.Data = bytes.Clone(p.Data)
		params, r.key.Method = p, localipc.MediaUpload
	case localipc.MediaUploadBeginParams:
		if p.MIME != want.MIME || p.Bytes != want.Bytes || p.SHA256 != want.SHA256 {
			return nil, invalid
		}
		r.key.Method = localipc.MediaUploadBegin
	case localipc.MediaUploadChunkParams:
		if p.MIME != mime || p.Offset < 0 || len(p.Data) < 1 || len(p.Data) > localipc.MaxMediaUploadChunkBytes || p.Offset > want.Bytes-len(p.Data) {
			return nil, invalid
		}
		p.Data = bytes.Clone(p.Data)
		params, r.key.Method, r.next = p, localipc.MediaUploadChunk, p.Offset+len(p.Data)
	case localipc.MediaUploadCommitParams:
		if p.MIME != mime {
			return nil, invalid
		}
		r.key.Method, r.uploadID = localipc.MediaUploadCommit, p.UploadID
	case localipc.MediaExportParams:
		if p.MediaID != want.MediaID || mime != "image/webp" || !h.Allows(localipc.RootTurns) {
			return nil, invalid
		}
		r.key.Method = localipc.MediaExport
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if h.Mode != localipc.ModePersistent || h.Supports(localipc.GroupWorkflows) || !r.CanCheck(c) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if _, err := localipc.EncodeFrame(localipc.Request{InstanceID: h.InstanceID, RequestID: r.key.RequestID, Method: r.key.Method, Params: params}); err != nil {
		return nil, invalid
	}
	return &ChatMediaAttempt{write: &AgentControlAttempt{client: c, receipt: r.AgentControlReceipt, params: params}, receipt: r}, nil
}

func (a *ChatMediaAttempt) WriteOnce(ctx context.Context) (ChatMediaResult, error) {
	return a.receipt.result(a.write.writeFrameOnce(ctx))
}

func (c *Client) CheckChatMedia(ctx context.Context, r ChatMediaReceipt) (ChatMediaResult, error) {
	if !r.CanCheck(c) {
		return r.result(nil)
	}
	return r.result(c.receiptFrame(ctx, r.key))
}

func (r ChatMediaReceipt) result(frame localipc.Frame) (ChatMediaResult, error) {
	if e, ok := frame.(localipc.Error); ok {
		_, err := r.outcome(e)
		return ChatMediaResult{}, err
	}
	if f, ok := frame.(localipc.Result); ok && f.RequestID == r.key.RequestID {
		method, w := r.key.Method, r.want
		switch v := f.Value.(type) {
		case localipc.MediaUploadBeginResult:
			if method == localipc.MediaUploadBegin && handoffRunID.MatchString(v.UploadID) && v.NextOffset == 0 {
				return ChatMediaResult{UploadID: v.UploadID}, nil
			}
		case localipc.MediaUploadChunkResult:
			if method == localipc.MediaUploadChunk && v.NextOffset == r.next {
				return ChatMediaResult{NextOffset: v.NextOffset}, nil
			}
		case localipc.MediaUploadResult:
			if method == localipc.MediaUpload && handoffRunID.MatchString(v.MediaID) && v.MIME == w.MIME && v.Bytes == w.Bytes && v.SHA256 == w.SHA256 {
				return ChatMediaResult{MediaID: v.MediaID}, nil
			}
		case localipc.MediaUploadCommitResult:
			video := (providerapi.MediaRef{MIME: w.MIME}).IsVideo()
			if method == localipc.MediaUploadCommit && handoffRunID.MatchString(v.MediaID) && v.MediaID != r.uploadID &&
				v.MIME == w.MIME && v.Bytes == w.Bytes && v.SHA256 == w.SHA256 &&
				(video && v.UploadID == "" && v.DurationMS > 0 && v.DurationMS <= providerapi.MaxVideoDurationMS ||
					!video && v.UploadID == r.uploadID && v.DurationMS == 0) {
				return ChatMediaResult{MediaID: v.MediaID, DurationMS: v.DurationMS}, nil
			}
		case localipc.MediaExportResult:
			if method == localipc.MediaExport && v.MediaID == w.MediaID && v.Bytes == w.Bytes && v.SHA256 == w.SHA256 {
				return ChatMediaResult{}, nil
			}
		}
	}
	return ChatMediaResult{}, localipc.Error{RequestID: r.key.RequestID, Code: localipc.CodeRunUnresolved}
}
