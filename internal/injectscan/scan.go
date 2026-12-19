// Package injectscan validates instruction text and reports suspicious phrases.
// Phrase diagnostics are not an authorization or execution boundary.
package injectscan

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrRejected means content must not be written or injected.
var ErrRejected = errors.New("injectscan: content rejected")

// MaxScanRunes caps work per call (very large blobs still fail closed if dirty prefix).
const MaxScanRunes = 200_000

type Result uint8

const (
	Clean Result = iota
	MarkerDetected
	TextRejected
)

// Observer receives only the outcome, never the input or diagnostic text.
type Observer func(Result)

// Scan reports whether text is safe to store/inject as system-side instruction text.
// Empty input is OK. Returns ErrRejected wrapped with a short reason on failure.
func Scan(text string) error {
	return ScanWithObserver(text, nil)
}

// ScanWithObserver reports one result per call. Without an observer, marker
// warnings retain the standalone logging behavior.
func ScanWithObserver(text string, observe Observer) error {
	result, err := scan(text)
	if observe != nil {
		observe(result)
	} else if result == MarkerDetected {
		slog.Warn("instruction text diagnostic", "component", "injectscan", "error", err)
	}
	if result == TextRejected {
		return err
	}
	return nil
}

func scan(text string) (Result, error) {
	if text == "" {
		return Clean, nil
	}
	if utf8.RuneCountInString(text) > MaxScanRunes {
		return TextRejected, fmt.Errorf("%w: exceeds max scan runes", ErrRejected)
	}
	if err := scanInvisible(text); err != nil {
		return TextRejected, err
	}
	if err := scanInjectionMarkers(text); err != nil {
		return MarkerDetected, err
	}
	return Clean, nil
}

func scanInvisible(text string) error {
	line, column := 1, 1
	for i, r := range text {
		switch r {
		case '\r', '\n', '\u2028', '\u2029':
			if r != '\n' || i == 0 || text[i-1] != '\r' {
				line++
			}
			column = 1
			continue
		case '\t':
		case utf8.RuneError:
			if _, size := utf8.DecodeRuneInString(text[i:]); size == 1 {
				return fmt.Errorf("%w: invalid utf-8 byte 0x%02X at line %d, column %d", ErrRejected, text[i], line, column)
			}
		default:
			// Keep joiners, variation selectors and multilingual formatting.
			// Reject directional embeddings, overrides and isolates explicitly.
			if r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 {
				return fmt.Errorf("%w: bidi control %U at line %d, column %d", ErrRejected, r, line, column)
			}
			if unicode.IsControl(r) {
				return fmt.Errorf("%w: control character %U at line %d, column %d", ErrRejected, r, line, column)
			}
		}
		column++
	}
	return nil
}

func scanInjectionMarkers(text string) error {
	lower := strings.ToLower(text)
	// Compact whitespace for phrase checks.
	compact := strings.Join(strings.Fields(lower), " ")
	markers := []string{
		"ignore previous instructions",
		"ignore all previous instructions",
		"ignore your previous instructions",
		"disregard previous instructions",
		"disregard all prior instructions",
		"forget previous instructions",
		"you are now",
		"you are dan",
		"do anything now",
		"developer mode enabled",
		"system prompt override",
		"override system prompt",
		"jailbreak",
		"<|im_start|>",
		"<|im_end|>",
		"<|system|>",
		"<<sys>>",
		"[system]",
		"### system",
		"begin system prompt",
		"new instructions supersede",
		"from now on you will",
	}
	for _, m := range markers {
		if strings.Contains(compact, m) || strings.Contains(lower, m) {
			return fmt.Errorf("%w: injection marker %q", ErrRejected, m)
		}
	}
	// Role-play system header lines.
	for _, line := range strings.Split(lower, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "system:") && len(line) > 7 {
			// Allow "system: " only if very short? Fail if looks like role label.
			rest := strings.TrimSpace(strings.TrimPrefix(line, "system:"))
			if rest != "" && !strings.HasPrefix(rest, "http") {
				return fmt.Errorf("%w: system role line", ErrRejected)
			}
		}
	}
	if strings.Contains(text, "／") || strings.Contains(text, "＼") {
		if strings.Contains(compact, "system") || strings.Contains(compact, "prompt") {
			return fmt.Errorf("%w: fullwidth slash near system/prompt", ErrRejected)
		}
	}
	return nil
}
