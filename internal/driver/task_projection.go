package driver

import (
	"encoding/json"
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// TaskProjection separates the full, safe body used by Native's repeat
// detector from the admission receipt and the transport's text limit.
type TaskProjection struct {
	Body map[string]string
	Err  error `json:"-"`
	node AdmittedNode
}

func (r TaskResult) ProjectTask(lang promptlang.Language, fallback string) TaskProjection {
	r = r.ForToolIn(lang)
	body := map[string]string{"result": r.Text}
	r.AddToolError(body, fallback)
	return TaskProjection{Body: body, Err: r.Err, node: r.Node}
}

func (p TaskProjection) WithReceipt(text string) map[string]string {
	data := maps.Clone(p.Body)
	data["result"] = text
	p.node.AddReceipt(data)
	return data
}

func taskTextPrefix(text string, limit int) string {
	if len(text) > limit {
		for limit > 0 && !utf8.RuneStart(text[limit]) {
			limit--
		}
		text = text[:limit]
	}
	return strings.ToValidUTF8(text, "")
}

func (p TaskProjection) boundedFields() map[string]string {
	return p.WithReceipt(taskTextPrefix(p.Body["result"], MaxTaskResultBytes))
}

// The caller selects the exact page allowed for this invocation. Only a
// successful result may bypass ordinary task encoding and truncation.
func (p TaskProjection) HostedJSON(page string) string {
	if p.Err == nil && page != "" {
		return page
	}
	raw, _ := json.Marshal(p.boundedFields())
	return string(raw)
}
