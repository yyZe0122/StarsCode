package contextpack

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// ImportSummary takes already screened blocks in transcript order.
func ImportSummary(blocks []string, maxBytes int) string {
	return ImportSummaryFor("", blocks, maxBytes)
}

func ImportSummaryFor(lang promptlang.Language, blocks []string, maxBytes int) string {
	return ImportSummaryByPriority(lang, blocks, nil, maxBytes)
}

// ImportSummaryByPriority spends the extract budget in priority order,
// then emits the retained excerpts in transcript order. A nil priority
// uses the input order. Each retry starts with the same authorized blocks.
func ImportSummaryByPriority(lang promptlang.Language, blocks []string, priority []int, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	kept := make([]string, len(blocks))
	remaining, last := maxBytes, -1
	for pos := range blocks {
		i := pos
		if priority != nil {
			i = priority[pos]
		}
		block := strings.TrimSpace(blocks[i])
		if block == "" || !utf8.ValidString(block) {
			continue
		}
		text := extractiveExcerpt(block)
		if last >= 0 {
			// Never cut a higher-priority excerpt to mark a later omission.
			if len(text)+1 > remaining && remaining <= len("…") {
				if remaining == len("…") {
					kept[last] += "…"
				}
				break
			}
			remaining-- // newline
		}
		kept[i] = fitImportText(text, remaining)
		last = i
		remaining -= len(text)
		if remaining <= 0 {
			break
		}
	}
	if last < 0 {
		return fitImportText(lang.Text("[无共享资料。]", "[No shared context.]"), maxBytes)
	}
	return strings.Join(slices.DeleteFunc(kept, func(text string) bool { return text == "" }), "\n")
}

func fitImportText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	const marker = "…"
	if maxBytes < len(marker) {
		return "..."[:maxBytes]
	}
	cut := maxBytes - len(marker)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + marker
}
