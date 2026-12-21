package tui

import (
	"maps"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// IPC checks individual events and pages. The view also knows which starts
// it must have seen since its snapshot, across batches and page boundaries.
type coreToolCalls struct {
	after int64
	seen  map[int64]coreToolCall
	root  string // the root task whose full prefix has been read
}

type coreToolCall struct {
	owner, tool string
	admission   int64
	ended       bool
}

func (c *coreToolCalls) accept(start int64, kind, tool, owner string, admission int64) bool {
	if start == 0 {
		return true
	}
	if start <= admission {
		return false
	}
	if prior, ok := c.seen[start]; ok {
		if prior.ended || kind == "tool_start" || prior.owner != owner || prior.tool != tool || prior.admission != admission {
			return false
		}
	} else if kind != "tool_start" && (start > c.after || owner == c.root) {
		return false
	}
	if kind == "tool_end" && start > c.after {
		delete(c.seen, start)
		return true
	}
	if c.seen == nil {
		c.seen = make(map[int64]coreToolCall)
	}
	c.seen[start] = coreToolCall{owner, tool, admission, kind == "tool_end"}
	return true
}

// Live events can arrive before a requested process. Verify their starts
// before attaching the prefix, retaining any ends already seen on the wire.
func (c *coreToolCalls) joinRoot(tree string, open map[int64]coreToolCall) bool {
	for seq, live := range c.seen {
		start, recorded := open[seq]
		if seq > c.after || !recorded && live.owner != tree {
			continue
		}
		live.ended = false
		if live != start {
			return false
		}
	}
	if len(open) != 0 {
		maps.Copy(open, c.seen)
		c.seen = open
	}
	c.root = tree
	return true
}

func (h *coreHistory) acceptsTools(page localipc.RootHistoryPage, dir coreHistoryDirection) bool {
	if len(h.pages) == 0 || page.NextBeforeSeq == 0 {
		return true
	}
	pages := []localipc.RootHistoryPage{page}
	if dir == coreHistoryOlder {
		pages = append(pages, h.pages...)
	} else if dir == coreHistoryNewer {
		pages = slices.Concat(h.pages, pages)
	} else {
		return true
	}
	calls := coreToolCalls{after: pages[0].NextBeforeSeq - 1}
	for _, part := range pages {
		for _, row := range part.Records {
			if !calls.accept(row.ToolCallSeq, row.Type, row.Tool, row.RunID, 0) {
				return false
			}
		}
	}
	return true
}
