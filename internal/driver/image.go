package driver

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const GenerateImageDescription = "Generate one image when needed, at most once this turn. Provide a standalone drawing prompt of at most 8192 UTF-8 bytes. Set use_attachment only to use the user's image from this turn. No files, URLs or media IDs."

const GenerateImageSchema = `{"type":"object","required":["prompt"],"additionalProperties":false,"properties":{
"prompt":{"type":"string","minLength":1,"maxLength":8192,"pattern":"\\S"},
"use_attachment":{"type":"boolean","default":false}}}`

const ImageGenerated = "Image staged privately. Preview requires successful completion of this turn."
const ImageGenerationFailed SelectionError = "image_generation_failed"

func ImageGeneratedText(lang promptlang.Language) string {
	return lang.Text("图片已私下暂存，本轮成功完成后方可预览。", ImageGenerated)
}

type ImageArguments struct {
	Prompt        string
	UseAttachment bool
}

// Validate decoded text before Native saves the tool call and provider replay.
var inlineMediaURL = regexp.MustCompile(`(?i)data:(?:image|audio|video)/[^,\s]+,`)

func (a ImageArguments) Valid() bool {
	return len(a.Prompt) <= 8192 && utf8.ValidString(a.Prompt) && strings.TrimSpace(a.Prompt) != "" &&
		!inlineMediaURL.MatchString(a.Prompt)
}

// Match complete escapes first so a lone surrogate cannot be converted to
// a replacement character by encoding/json before the prompt is checked.
var imageEscapes = regexp.MustCompile(`\\\\|\\u(?:[dD][89aAbB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}|[dD][89a-fA-F][0-9a-fA-F]{2})`)

func ParseImageArguments(raw json.RawMessage) (ImageArguments, error) {
	var args ImageArguments
	if decodeTaskFields(raw, map[string]any{"prompt": &args.Prompt, "use_attachment": &args.UseAttachment}) != nil || !args.Valid() {
		return ImageArguments{}, InvalidSelection
	}
	for _, escape := range imageEscapes.FindAll(raw, -1) {
		if len(escape) == 6 {
			return ImageArguments{}, InvalidSelection
		}
	}
	return args, nil
}

// Native supplies the same step counter used for chat and compaction.
// Official backends admit only turns without a logical step limit.
type ImageGenerator func(ctx context.Context, args ImageArguments, claim func(context.Context) error) (providerapi.Usage, error)

func (generate ImageGenerator) Hosted(ctx context.Context, args ImageArguments, deadline time.Time, lang promptlang.Language) TaskResult {
	if generate == nil {
		return TaskResult{Err: PermissionUnsupported}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if _, err := generate(ctx, args, nil); err != nil {
		return TaskResult{Err: err}
	}
	return TaskResult{Text: ImageGeneratedText(lang)}
}
