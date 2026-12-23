package openairesponses

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errUnexpectedMedia = errors.New("unexpected media in Responses output")

// Even an unauthenticated text request can receive an inline media error.
func (p *Provider) statusError(response *http.Response, redact bool) error {
	err := providerhttp.StatusError(p.name, response, errorUsage)
	var remote *providerapi.ProviderError
	if !redact && errors.As(err, &remote) && providerhttp.HasInlineMedia(remote.Err.Error()) {
		remote.Err = providerhttp.RedactedDetail(remote.Err, "provider rejected the request")
	}
	return err
}

func containsMedia(raw json.RawMessage) bool {
	return !validOutputFields(raw, false)
}

// Replay keeps entire raw objects. Visit every key, including duplicates a
// map decoder would overwrite. Only a generation may carry the image tool.
func validOutputFields(raw json.RawMessage, generation bool) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	check := outputCheck{generation: generation}
	return check.value(decoder, "")
}

type outputCheck struct {
	generation bool
	sawImage   bool
}

func (c *outputCheck) value(d *json.Decoder, field string) bool {
	token, err := d.Token()
	if err != nil {
		return false
	}
	if c.generation {
		switch field {
		case "status":
			return token == "completed"
		case "error", "incomplete_details":
			return token == nil
		case "output_format":
			return token == "webp"
		case "action":
			return token == "generate"
		}
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			lower := strings.ToLower(name)
			if c.generation {
				// Struct decoding merges duplicates and accepts case aliases.
				if seen[name] || name != lower || name == "refusal" {
					return false
				}
				seen[name] = true
			}
			switch lower {
			case "image", "images", "audio", "video", "image_url", "video_url", "audio_url",
				"image_ref", "video_ref", "b64_json", "image_base64", "partial_image_b64", "partial_image_index":
				return false
			}
			if !c.value(d, lower) {
				return false
			}
		}
	case json.Delim('['):
		for d.More() {
			if !c.value(d, "") {
				return false
			}
		}
	default:
		v, ok := token.(string)
		if !ok {
			return true
		}
		if field == "type" {
			if c.generation && v == "image_generation" {
				return true // echoed tool declaration or tool_choice
			}
			if c.generation && v == "image_generation_call" && !c.sawImage {
				c.sawImage = true
				return true
			}
			kind := strings.ToLower(v)
			if strings.Contains(kind, "image") || strings.Contains(kind, "audio") || strings.Contains(kind, "video") {
				return false
			}
		}
		return !providerhttp.HasInlineMedia(v)
	}
	_, err = d.Token()
	return err == nil
}
