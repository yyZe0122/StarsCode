package core

import (
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func (c *Core) packRootTurnItems(ctx context.Context, p localipc.RootTurnItemsParams, start int64, items []projectedTurnItem, budget int) (localipc.RootTurnItemsResult, error) {
	page := localipc.RootTurnItemsPage{
		TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: p.RunID, StartSeq: start, Section: p.Section,
		Items: []localipc.TurnItem{}, EOF: true,
	}
	var zero localipc.RootTurnItemsResult
	if len(items) == 0 && p.ItemIndex == 0 && p.Offset == 0 {
		return localipc.RootTurnItemsResult{RootTurnItems: page}, nil
	}
	if p.ItemIndex < 0 || p.ItemIndex >= int64(len(items)) {
		return zero, errInvalidHistoryCursor
	}

	offset := p.Offset
	for index := p.ItemIndex; index < int64(len(items)); index++ {
		if err := context.Cause(ctx); err != nil {
			return zero, err
		}
		item, err := c.turnItem(ctx, items[index], index, offset, p.IncludeInput)
		if err != nil {
			return zero, err
		}
		if !p.ToolCalls {
			item.ToolCallSeq = 0
		}
		offset = 0
		next := item.NextCursor()
		raw, err := json.Marshal(item)
		if err != nil {
			return zero, err
		}
		if turnItemsHeaderSize(page, next, len(items))+len(raw) > budget {
			if len(page.Items) > 0 {
				break // Preserve the complete next item for a fresh frame.
			}
			if item.Text == "" || item.Type == driver.ModelFallback {
				return zero, errInvalidHistoryCursor
			}
			// The complete item cannot fit by itself. Reserve space for the
			// longest possible continuation offset and the omitted text field.
			text := item.Text
			item.Text = ""
			metadata, err := json.Marshal(item)
			if err != nil {
				return zero, err
			}
			continuation := localipc.TurnItemCursor{ItemIndex: index, Offset: item.TextBytes}
			free := budget - turnItemsHeaderSize(page, continuation, len(items)) - len(metadata) - len(`,"text":""`)
			end := 0
			for _, char := range text {
				free -= escapedRuneSize(char)
				if free < 0 {
					break
				}
				end += utf8.RuneLen(char)
			}
			if end == 0 {
				return zero, errInvalidHistoryCursor
			}
			item.Text = text[:end]
			next = item.NextCursor()
		}
		page.Items = append(page.Items, item)
		page.EOF = next.ItemIndex == int64(len(items))
		if page.EOF {
			page.Next = nil
			break
		}
		page.Next = &next
		if next.Offset != 0 {
			break
		}
		budget -= len(raw) + 1 // plus the separator before the next item
	}
	return localipc.RootTurnItemsResult{RootTurnItems: page}, nil
}

func turnItemsHeaderSize(page localipc.RootTurnItemsPage, next localipc.TurnItemCursor, count int) int {
	page.EOF, page.Next = next.ItemIndex == int64(count), nil
	if !page.EOF {
		page.Next = &next
	}
	page.Items = nil
	// All header fields are scalar values and the optional numeric cursor.
	raw, _ := json.Marshal(localipc.RootTurnItemsResult{RootTurnItems: page})
	return len(raw)
}

// turn_items owns the item boundaries, metadata and counts. The committed
// event cache supplies only the immutable text and per-chunk sequence offsets
// needed to clip a merged delta or thinking block at a historical head.
func indexedTurnItems(ctx context.Context, db *session.SQLiteStore, tree, run, section string, count int, cache []projectedTurnItem) ([]projectedTurnItem, error) {
	if count != len(cache) {
		return nil, errStorage
	}
	items := make([]projectedTurnItem, 0, count)
	for len(items) < count {
		rows, err := db.ListTurnItems(ctx, tree, run, section, int64(len(items)), min(128, count-len(items)))
		if err != nil || len(rows) == 0 {
			return nil, errStorage
		}
		for _, r := range rows {
			text := cache[len(items)]
			var meta itemSummary
			if r.ItemIndex != int64(len(items)) || r.FirstSeq != text.FirstSeq || r.LastSeq != text.LastSeq || r.Kind != text.Type || r.TextBytes != text.TextBytes ||
				json.Unmarshal(r.Meta, &meta) != nil || meta.ToolCallSeq != text.ToolCallSeq || meta.Tool != text.Tool {
				return nil, errStorage
			}
			item := localipc.TurnItem{Type: r.Kind, At: meta.At, FirstSeq: r.FirstSeq, LastSeq: r.LastSeq, TextBytes: r.TextBytes, Text: text.Text, Tool: meta.Tool, ToolCallSeq: meta.ToolCallSeq, SteerID: meta.SteerID, Issues: meta.Issues, Candidate: meta.Candidate}
			items = append(items, projectedTurnItem{TurnItem: item, input: meta.Input, chunks: slices.Clip(text.chunks), ends: slices.Clip(text.ends)})
		}
	}
	return items, nil
}
