package driver

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// These are the per-action rules behind the frozen, tool-wide schemas.
// Missing optional fields remain in the decoder's destination map.
type actionSpec struct {
	tool               string
	required, optional []string
}

var actionSpecs = map[string]actionSpec{
	"state":            {"task", nil, []string{"after_id", "node_id"}},
	"seed":             {"task", []string{"state_seq", "outputs"}, nil},
	"step":             {"task", []string{"state_seq"}, []string{"node_id", "task_id", "model", "brief"}},
	"rework":           {"task", []string{"state_seq", "edge_id", "review_seq"}, nil},
	"complete":         {"task", []string{"state_seq"}, []string{"checks"}},
	"ask":              {"task", []string{"state_seq", "node_id", "attempt_no", "port_id", "question"}, nil},
	"request_decision": {"task", []string{"state_seq", "issue", "basis", "scope"}, nil},
	"read":             {"task_notebook", []string{"section"}, []string{"offset"}},
	"write":            {"task_notebook", []string{"section", "expected_version", "text"}, nil},
	"ack_requirements": {"task_notebook", []string{"through_seq"}, nil},
	"read_artifact":    {"task_notebook", []string{"node_id", "attempt_no", "port_id", "sha256"}, []string{"offset"}},
}

var notebookSections = map[string][]string{
	"read":  {"overview", "requirements", "progress", "notes", "plan", "data"},
	"write": {"notes", "plan", "data"},
}

type argumentProblem struct{ action, field, reason string }

func (argumentProblem) Error() string { return string(InvalidSelection) }
func (argumentProblem) Unwrap() error { return InvalidSelection }

func decodeAction(raw json.RawMessage, tool string, star bool, targets map[string]any) (map[string]any, error) {
	var tag struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &tag) != nil {
		return nil, argumentProblem{"", "action", "object"}
	}
	action := tag.Action
	spec, ok := actionSpecs[action]
	if !ok || spec.tool != tool || !star && action != "read" && action != "write" {
		return nil, argumentProblem{"", "action", tool}
	}
	fields := map[string]any{"action": targets["action"]}
	for _, names := range [][]string{spec.required, spec.optional} {
		for _, name := range names {
			fields[name] = targets[name]
		}
	}
	if key, problem := consumeTaskFields(raw, fields); problem != "" {
		// Never keep an unknown key, even for the private tool reply.
		if problem == "unexpected" && (key == "action" || slices.Contains(spec.required, key) || slices.Contains(spec.optional, key)) {
			problem = "duplicate"
		} else if targets[key] == nil && key != "state_seq" {
			key = ""
		}
		return nil, argumentProblem{action, key, problem}
	}
	for _, name := range spec.required {
		if fields[name] != nil {
			return nil, argumentProblem{action, name, "missing"}
		}
	}
	return fields, nil
}

func fieldExpectation(lang promptlang.Language, action, field string) string {
	switch field {
	case "state_seq":
		return lang.Text("最新正十进制字符串", "latest positive decimal string")
	case "review_seq", "through_seq":
		return lang.Text("正十进制字符串", "positive decimal string")
	case "offset", "expected_version":
		return lang.Text("非负整数", "nonnegative integer")
	case "attempt_no":
		return lang.Text("正整数", "positive integer")
	case "section":
		return strings.Join(notebookSections[action], "|")
	case "text", "brief":
		return lang.Text("非空白文本，最多 8192 字节", "nonblank text up to 8192 bytes")
	case "question", "issue", "basis", "scope":
		return lang.Text("非空白短文，最多 1536 字节", "nonblank text up to 1536 bytes")
	case "checks":
		return lang.Text("逐项列出 requirement_seq 正十进制字符串和 verdict。verified 须附 basis 和当前 evidence_ref，缺证用 unverified，失败用 failed",
			"one verdict per positive decimal requirement_seq string. Include basis and current evidence_ref for verified, use unverified for gaps or failed for failures")
	case "after_id":
		return "next_after_id"
	case "node_id":
		if action == "state" {
			return lang.Text("仅查 ready 中 auto_model 行星的候选", "only for model choices of a ready auto_model planet")
		}
		if action == "step" {
			return "ready"
		}
	case "model":
		return lang.Text("仅首次 auto_model，复制完整候选引用，不带 task_id", "exact first-step auto_model choice without task_id")
	case "outputs":
		return lang.Text("复制全部 seed_outputs 的 port_id、type_id、modality 组成数组，仅文本另加 text 或 path 之一",
			"array copying port_id, type_id and modality of every seed_output, adding either text or path for text only")
	case "edge_id":
		return "reworks"
	case "sha256":
		return lang.Text("64 位小写十六进制", "64 lowercase hex digits")
	}
	return lang.Text("有效标识字符串", "valid ID string")
}

// ActionUsage is used only for the actions the host chose to advertise.
func ActionUsage(lang promptlang.Language, action string) string {
	return WorkflowActionUsage(lang, action, false)
}

func WorkflowActionUsage(lang promptlang.Language, action string, retained bool) string {
	if retained && (action == "ask" || action == "request_decision") {
		return ""
	}
	spec := actionSpecs[action]
	var parts []string
	for _, field := range spec.required {
		parts = append(parts, field+"="+fieldExpectation(lang, action, field))
	}
	if action == "step" {
		parts = append(parts, lang.Text("ready 的 node_id 或已绑定的 task_id，至少一项", "ready node_id or bound task_id or both"))
	}
	for _, field := range spec.optional {
		if action == "step" && (field == "node_id" || field == "task_id") || retained && (field == "brief" || field == "checks") {
			continue
		}
		parts = append(parts, "["+field+"="+fieldExpectation(lang, action, field)+"]")
	}
	if action == "state" {
		parts = append(parts, lang.Text("不带 state_seq。翻页时序号变化须从头读。", "Omit state_seq. Restart paging if it changes."))
	}
	return strings.Join(parts, " ")
}

// ActionExample selects only the fields of the requested action from
// trusted page values. Never invent a missing target or a seed payload.
func ActionExample(action string, values map[string]string) map[string]string {
	spec, ok := actionSpecs[action]
	if !ok || action == "step" && values["node_id"] == "" && values["task_id"] == "" {
		return nil
	}
	out := map[string]string{"action": action}
	for _, key := range spec.required {
		if values[key] == "" {
			return nil
		}
		out[key] = values[key]
	}
	for _, key := range spec.optional {
		if values[key] != "" {
			out[key] = values[key]
		}
	}
	return out
}

// Only host-generated diagnoses cross this boundary. No validator, path,
// credential, model text or arbitrary error string is interpolated.
func ActionHint(err error, lang promptlang.Language) string {
	switch e := err.(type) {
	case argumentProblem:
		switch e.reason {
		case "task":
			return lang.Text(`请指定 action。查询格式 {"action":"state"}`, `Specify action. Query with {"action":"state"}`)
		case "task_notebook":
			return lang.Text(`请指定 action。读取格式 {"action":"read","section":"overview"}`, `Specify action. Read with {"action":"read","section":"overview"}`)
		case "object":
			return lang.Text("请传入单个含 action 的 UTF-8 JSON 对象。", "Supply one UTF-8 JSON object with action.")
		case "duplicate":
			return e.action + " — " + e.field + lang.Text(" 重复。每个字段只传一次。", " is duplicated. Supply each field once.")
		case "unexpected":
			if e.field != "" {
				return e.action + lang.Text(" 不接受 ", " does not accept ") + e.field + lang.Text("，请省略。", ". Omit it.")
			}
			return e.action + lang.Text(" 含多余字段。仅使用 ", " has extra fields. Use only ") + ActionUsage(lang, e.action)
		case "target":
			return "step — " + ActionUsage(lang, "step")
		default:
			return e.action + " — " + e.field + lang.Text(" 需要", " requires ") + fieldExpectation(lang, e.action, e.field)
		}
	case notebookProblem:
		switch e {
		case NotebookVersionConflict:
			return lang.Text("write 的 expected_version 已过期。先重读分区，核对版本和内容。", "Stale write expected_version. Read the section again and check its version and contents.")
		case NotebookReadRequired:
			return lang.Text("确认前须从 offset=0 连续读完 requirements 并处理补充。through_seq 用最后处理的补充序号字符串。",
				"Read requirements from offset=0 without gaps and address them before acknowledging. Use the last handled supplement sequence string for through_seq.")
		case NotebookArtifactStale:
			return lang.Text("read_artifact 版本不符。重读 state，按 artifacts 核对 node_id、attempt_no、port_id 和 sha256，即使摘要相同也要核对尝试。不要重复 seed。",
				"Stale read_artifact version. Reread state and check node_id, attempt_no, port_id and sha256 in artifacts even if the digest is unchanged. Do not repeat seed.")
		case NotebookNotInline:
			return lang.Text("read_artifact 只接受内联文本。按路径交付的文件不能通过此通道读取。",
				"read_artifact accepts inline text only. Files delivered by path are unavailable here.")
		case NotebookSummaryUnavailable:
			return lang.Text("task_summary 由路径交付或缺少来源记录。用 task_notebook 读取 requirements 核对用户原要求，禁止重复 seed。",
				"task_summary came from a path or has no recorded source. Read requirements in task_notebook to check the original request. Do not repeat seed.")
		}
	}
	return ""
}

type notebookProblem uint8

const (
	NotebookVersionConflict notebookProblem = iota + 1
	NotebookReadRequired
	NotebookArtifactStale
	NotebookNotInline
	NotebookSummaryUnavailable
)

func (notebookProblem) Error() string { return string(NotebookFailed) }
func (notebookProblem) Unwrap() error { return NotebookFailed }
