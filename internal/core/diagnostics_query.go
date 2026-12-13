package core

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const errDiagnosticsUnavailable = localipc.CommandError("diagnostics_unavailable")

func (c *Core) LogsLive(seq diagnostics.Sequence) (diagnostics.LiveView, error) {
	if c.diag == nil {
		return diagnostics.LiveView{}, errDiagnosticsUnavailable
	}
	view, err := c.diag.ReadLive(seq)
	if err != nil {
		return diagnostics.LiveView{}, errDiagnosticsUnavailable
	}
	return view, nil
}

func (c *Core) LogsQuery(ctx context.Context, requestID string, p localipc.LogsQueryParams) (localipc.LogsQueryResult, error) {
	view, err := c.LogsLive(0)
	if err != nil {
		return localipc.LogsQueryResult{}, err
	}
	head := view.Head
	if p.HeadSeq != nil {
		head = *p.HeadSeq
	}
	if head > view.Head || p.AfterSeq != nil && *p.AfterSeq > head || p.BeforeSeq != nil && *p.BeforeSeq > head {
		return localipc.LogsQueryResult{}, localipc.CommandError("cursor_ahead")
	}
	through := head
	if p.BeforeSeq != nil {
		through = max(0, *p.BeforeSeq-1)
	}
	if err := ctx.Err(); err != nil {
		return localipc.LogsQueryResult{}, err
	}
	floor, rows, err := c.diag.ReadHistory(p.AfterSeq, through)
	if err != nil {
		return localipc.LogsQueryResult{}, errDiagnosticsUnavailable
	}
	if err := ctx.Err(); err != nil {
		return localipc.LogsQueryResult{}, err
	}
	page := localipc.LogsPage{HeadSeq: head, FloorSeq: min(floor, head), IngressDropped: view.IngressDropped}
	p.Limit = cmp.Or(p.Limit, localipc.LogsDefaultLimit)
	for {
		result := packLogsPage(page, p, through, rows)
		// EncodeFrame includes the real request ID, metadata and length header.
		// Each entry plus a separator fits in 4 KiB. Even with the entire
		// receipt envelope, 255 always fit. Only a full page can need a retry.
		_, err := localipc.EncodeFrame(localipc.Result{RequestID: requestID, Value: result})
		if err == nil {
			return result, nil
		}
		if !errors.Is(err, localipc.ErrFrameSize) || len(result.LogsPage.Entries) != localipc.LogsMaxLimit {
			return localipc.LogsQueryResult{}, errDiagnosticsUnavailable
		}
		p.Limit--
	}
}

func packLogsPage(page localipc.LogsPage, p localipc.LogsQueryParams, through diagnostics.Sequence, rows []diagnostics.Entry) localipc.LogsQueryResult {
	forward := p.AfterSeq != nil
	page.Entries = make([]diagnostics.Entry, 0, min(p.Limit, len(rows)))
	var cursor diagnostics.Sequence
	for i := range rows {
		if !forward {
			i = len(rows) - 1 - i
		}
		entry := rows[i]
		cursor = entry.Seq
		if p.Matches(entry) {
			page.Entries = append(page.Entries, entry)
			if len(page.Entries) == p.Limit {
				break
			}
		}
	}
	if forward {
		if cursor != 0 {
			page.NextAfterSeq, page.HasMore = &cursor, cursor < page.HeadSeq
		}
		if *p.AfterSeq < page.FloorSeq {
			page.Gap = &localipc.LogGapRange{Code: "cursor_expired", FromSeq: *p.AfterSeq + 1, ToSeq: page.FloorSeq}
		}
	} else {
		slices.Reverse(page.Entries)
		if cursor != 0 {
			page.NextBeforeSeq, page.HasMore = &cursor, cursor-page.FloorSeq > 1
		}
		// The missing prefix is reached only after the retained rows run out.
		if end := min(through, page.FloorSeq); !page.HasMore && end > 0 {
			page.Gap = &localipc.LogGapRange{Code: "cursor_expired", FromSeq: 1, ToSeq: end}
		}
	}
	return localipc.LogsQueryResult{LogsPage: page}
}
