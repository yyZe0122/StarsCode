package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func TestBoundTextFor(t *testing.T) {
	text := strings.Repeat("🌟 原文 keep ", 8)
	for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
		marker := lang.Text("\n... 输出已截断 ...\n", "\n... output truncated ...\n")
		for limit := -1; limit <= len(text)+1; limit++ {
			got := BoundTextFor(lang, text, limit)
			if len(got) > max(0, limit) || !utf8.ValidString(got) || lang != promptlang.ZH && got != BoundText(text, limit) {
				t.Fatalf("%s limit %d: %q", lang, limit, got)
			}
			switch {
			case limit >= len(text):
				if got != text {
					t.Fatal("changed an untruncated result")
				}
			case limit < len(marker):
				if !strings.HasPrefix(text, got) || limit >= len("🌟") && got == "" {
					t.Fatalf("small limit %d: %q", limit, got)
				}
			default:
				head, tail, ok := strings.Cut(got, marker)
				if !ok || !strings.HasPrefix(text, head) || !strings.HasSuffix(text, tail) {
					t.Fatalf("limit %d: %q", limit, got)
				}
			}
		}
	}
}

func TestRegistryPromptLanguageTruncation(t *testing.T) {
	const limit = 512
	text := strings.Repeat("原文🌟<>\" keep ", 100)
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		r := NewFor(lang, &FileVersions{})
		r.MaxOutput = limit
		for name, value := range map[string]any{"plain": Result{Text: text}, "structured": map[string]string{"text": text}} {
			r.Register(Tool{Name: name, ReadOnly: true, Schema: Schema(`{}`), Handler: func(context.Context, Env, json.RawMessage) (any, error) { return value, nil }})
			got, err := r.Execute(t.Context(), Env{}, name, json.RawMessage(`{}`))
			raw := []byte(text)
			if name == "structured" {
				raw, _ = json.Marshal(value)
				if !json.Valid([]byte(got.Text)) {
					t.Fatalf("invalid envelope %q", got.Text)
				}
			}
			if err != nil || got.Digest != sha256.Sum256(raw) || len(got.Text) > limit || !strings.Contains(got.Text, lang.Text("输出已截断", "output truncated")) {
				t.Fatalf("%s %s output %q, %v", lang, name, got.Text, err)
			}
			r.MaxOutput = 12
			small, err := r.Execute(t.Context(), Env{}, name, json.RawMessage(`{}`))
			if (err != nil) != (name == "structured") || len(small.Text) > r.MaxOutput || !utf8.ValidString(small.Text) {
				t.Fatalf("%s %s tiny output %q, %v", lang, name, small.Text, err)
			}
			r.MaxOutput = limit
		}
	}
}
