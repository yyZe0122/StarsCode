package contextpack

import (
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// ImportSummary takes already screened history blocks, highest priority
// first. Reuse ExtractiveSummary's per-message excerpt without assigning
// roles or reordering the caller's selection into transcript order.
func ImportSummary(blocks []string, maxBytes int) string {
	return ImportSummaryFor("", blocks, maxBytes)
}

func ImportSummaryFor(lang promptlang.Language, blocks []string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	var out strings.Builder
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" || !utf8.ValidString(block) {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(extractiveExcerpt(block))
		if out.Len() > maxBytes {
			break
		}
	}
	text := out.String()
	if text == "" {
		text = lang.Text("[无共享资料。]", "[No shared context.]")
	}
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
