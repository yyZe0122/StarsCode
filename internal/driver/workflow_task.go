package driver

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	MaxWorkflowBriefBytes = 8 << 10
	MaxWorkflowNoteBytes  = 1536
)

// WorkflowAction carries one supervisor request. Only the host can resolve
// graph membership, continuation bindings and the frozen output declarations.
type WorkflowAction struct {
	Action    string
	StateSeq  int64
	AfterID   string
	NodeID    string
	TaskID    string
	Model     string
	EdgeID    string
	ReviewSeq int64
	Outputs   json.RawMessage
	Brief     string
	Checks    []WorkflowCheck
	AttemptNo int
	PortID    string
	Question  string
	Issue     string
	Basis     string
	Scope     string
}

type WorkflowCheck struct {
	RequirementSeq int64                `json:"requirement_seq,string"`
	Verdict        string               `json:"verdict"`
	Basis          string               `json:"basis,omitempty"`
	EvidenceRef    *WorkflowEvidenceRef `json:"evidence_ref,omitempty"`
}

type WorkflowEvidenceRef struct {
	NodeID    string `json:"node_id"`
	AttemptNo int    `json:"attempt_no"`
	PortID    string `json:"port_id"`
}

// RequiresSupervision distinguishes additions to the original task grammar.
func (a WorkflowAction) RequiresSupervision() bool {
	return a.Action == "ask" || a.Action == "request_decision" || a.Brief != "" || a.Checks != nil ||
		a.AttemptNo != 0 || a.PortID != "" || a.Question != "" || a.Issue != "" || a.Basis != "" || a.Scope != ""
}

const retainedWorkflowDescription = `Supervise one action at a time. When blocked, report the reason and human_actions, end this turn and wait for the user. Do not repeat step. Read state, passing next_after_id as after_id until no more pages remain. Use the latest state_seq for every change. If it changes during paging, start reading again. When can_seed is true in the first turn, collect all seed_outputs across pages before stepping. Call seed once with outputs covering every declared port exactly once. Copy port_id, type_id and modality unchanged. Only for an exact {"port_id":"task_summary","type_id":"task_summary","modality":"text"} declaration, supply a nonblank "text" field summarizing only this task's goal, constraints and deliverables for the connected inputs. Never copy the full history or invent a port. Preserve the purpose of other text ports. For image or video copy only the three fields. The host supplies the bound attachment. For a ready auto_model planet use state with node_id to list eligible models, keeping node_id when paging with next_after_id. Choose by task and capabilities and copy one exact model into its first step. Omit model to accept the preselection. Never specify model for any other step. Use step with node_id or task_id or both, rework with edge_id and review_seq, or complete when can_complete is true.`

func retainedTaskDescription(lang promptlang.Language) string {
	return lang.Text(`每次只执行一个监督动作。若有 blocked，说明阻塞原因和用户可用的 human_actions，结束本轮等待用户处理，不要重复 step。用 state 查看进度，把 next_after_id 作为 after_id 逐页读完。每次变更必须使用最新 state_seq，翻页期间序号有变就从头重读。首轮 can_seed 为真时，先读齐各页全部 seed_outputs，再推进节点。只调用一次 seed，在 outputs 中逐一发布所有声明端口，每个恰好一次。原样复制 port_id、type_id 和 modality。仅对精确声明 {"port_id":"task_summary","type_id":"task_summary","modality":"text"}，用非空白的 "text" 字段只概括本次任务的目标、约束和交付要求，供相连的输入使用。禁止复制全部历史或虚构端口。其他文本端口保留各自用途。图片或视频只复制上述三个字段，由宿主提供已绑定的附件。对已就绪的 auto_model 行星，用 state 加 node_id 查询可用模型，按 next_after_id 翻页时保留 node_id。按任务和能力选出一个模型，将完整引用原样填入首次 step 的 model，省略则接受预选。其他 step 禁止指定 model。用 node_id 或 task_id 或两者一起发起 step，用 edge_id 和 review_seq 发起 rework，can_complete 为真时用 complete 申请完成。`, retainedWorkflowDescription)
}

const WorkflowTaskDescription = `Supervise one action at a time. Never edit files directly or bypass the graph. Read state, paging with next_after_id as after_id. Restart on change. Use the latest state_seq string for every change. When blocked, report why and show human_actions, then stop. Never retry an uncertain write.
If can_seed, read all seed_outputs first. Seed every port exactly once. Copy port_id, type_id and modality. Add nothing for media. For {"port_id":"task_summary","type_id":"task_summary","modality":"text"} use nonblank text with the goal, constraints and deliverables. Never copy the full history.
Step a ready node by node_id or bound task_id. Only the first auto_model step may select a model from state(node_id). A brief can focus this planet attempt. Never brief a gate. Rework only with an available edge_id and review_seq.
Check existing evidence first. Only ask about a fully delivered, permitted version if a gap remains and budget allows a read-only call. Stop on denial or an uncertain result. If a change has no authorized route, request a user decision and wait. When can_complete, check each original or added requirement. Only mark verified with your own basis and a current evidence_ref. Delivery or a claim alone is insufficient. Keep failures failed. Omitted checks are unverified.
Examples of syntax only. Copy actual IDs and sequences.
{"action":"step","state_seq":"2","node_id":"review","brief":"Check retries"}
{"action":"ask","state_seq":"5","node_id":"review","attempt_no":1,"port_id":"report","question":"Which cases ran?"}
{"action":"request_decision","state_seq":"6","issue":"Duplicate write","basis":"Two receipts","scope":"Retry logic"}
{"action":"complete","state_seq":"7","checks":[{"requirement_seq":"1","verdict":"unverified"}]}`

func workflowTaskDescription(lang promptlang.Language) string {
	return lang.Text(`一次只执行一个监督动作。禁止直接修改文件或绕过星链。用 state 查询，把 next_after_id 作为 after_id 续页，序号改变就重读。变更用最新 state_seq 字符串。遇 blocked 说明原因和 human_actions 并停止。写入结果不明时先核实，禁止重发。
can_seed 时先读齐 seed_outputs，一次 seed 全部端口，各一次。原样复制 port_id、type_id 和 modality，媒体不加字段。对 {"port_id":"task_summary","type_id":"task_summary","modality":"text"} 用非空白 text 概括目标、约束和交付要求。禁止复制全部历史。
用 node_id 或已绑定的 task_id 推进就绪节点。仅 auto_model 首次 step 可从该节点的 state 候选中选 model。brief 只给本次行星分派，禁止用于人工门。仅按可用 edge_id 和 review_seq 返工。
先查已有证据。仍有缺口且预算允许时，才能对已完整送达且获准的版本只读补查。拒绝或结果未知时停止。改写没有合法路线时请用户决定并等待。can_complete 时按原要求和补充逐项核对，仅凭送达或自述不能判定 verified，须附你的核对依据和有效 evidence_ref。失败保留 failed，漏项为 unverified。
以下仅示范格式，标识和序号按实际填写。
{"action":"step","state_seq":"2","node_id":"审查","brief":"关注重试"}
{"action":"ask","state_seq":"5","node_id":"审查","attempt_no":1,"port_id":"报告","question":"实际运行了哪些用例？"}
{"action":"request_decision","state_seq":"6","issue":"重复写入","basis":"出现两张回执","scope":"重试逻辑"}
{"action":"complete","state_seq":"7","checks":[{"requirement_seq":"1","verdict":"unverified"}]}`, WorkflowTaskDescription)
}

var WorkflowTaskSchema = workflowTaskSchema(promptlang.EN, false)

func workflowTaskSchema(lang promptlang.Language, retained bool) string {
	id := taskIdentifierSchema(lang)
	actions, extra := `"state","seed","step","rework","complete"`, ""
	if !retained {
		actions += `,"ask","request_decision"`
		short := `{"type":"string","minLength":1,"maxLength":1536,"pattern":"\\S","description":"` + lang.Text("最多 1536 个 UTF-8 字节。", "Up to 1536 UTF-8 bytes.") + `"}`
		version := `"node_id":` + id + `,"attempt_no":{"type":"integer","minimum":1},"port_id":` + id
		extra = `"brief":{"type":"string","minLength":1,"maxLength":8192,"pattern":"\\S","description":"` + lang.Text("本次行星的目标和关注点，最多 8192 个 UTF-8 字节。", "Focus for this planet attempt, up to 8192 UTF-8 bytes.") + `"},
"attempt_no":{"type":"integer","minimum":1},"port_id":` + id + `,"question":` + short + `,
"issue":` + short + `,"basis":` + short + `,"scope":` + short + `,
"checks":{"type":"array","minItems":1,"items":{"type":"object","required":["requirement_seq","verdict"],"additionalProperties":false,
"properties":{"requirement_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},"verdict":{"type":"string","enum":["verified","unverified","failed"]},
"basis":` + short + `,"evidence_ref":{"type":"object","required":["node_id","attempt_no","port_id"],"additionalProperties":false,"properties":{` + version + `}}}}},
`
	}
	return `{"type":"object","required":["action"],"additionalProperties":false,"properties":{
"action":{"type":"string","enum":[` + actions + `]},
"state_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
"after_id":{"type":"string","minLength":1},
"node_id":` + id + `,
"task_id":{"type":"string","minLength":1},
"model":{"type":"string","minLength":1,"description":"` + lang.Text("仅在 auto_model 行星首次 step 时可用。原样复制该节点的 state 所列模型引用。", "Only on the first step for an auto_model planet. Use an exact reference from state for this node.") + `"},
"edge_id":` + id + `,
"review_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
` + extra + `"outputs":{"type":"array","minItems":1,"items":{"type":"object","additionalProperties":false,
"description":"` + lang.Text("原样复制 port_id、type_id 和 modality。文本只附加 text 或工作区相对路径 path 之一。图片和视频不附加字段。", "Copy port_id, type_id and modality. For text add exactly one of text or a workspace-relative path. For image or video add nothing.") + `",
"required":["port_id","type_id","modality"],"properties":{
"port_id":` + id + `,"type_id":` + id + `,"modality":{"type":"string","enum":["text","image","video"]},
"text":{"type":"string"},"path":{"type":"string"}},
"anyOf":[
{"properties":{"modality":{"enum":["text"]}},"minProperties":4,"maxProperties":4},
{"properties":{"modality":{"enum":["image","video"]}},"maxProperties":3}
]}}}}`
}

// ParseHostedTask selects the grammar from the host binding, never the input.
func ParseHostedTask(raw json.RawMessage, workflowStar bool) (TaskWork, error) {
	return ParseHostedTaskFor(raw, workflowStar, false)
}

func ParseHostedTaskFor(raw json.RawMessage, workflowStar, retained bool) (TaskWork, error) {
	if workflowStar {
		action, err := parseWorkflowAction(raw)
		if retained && (err != nil || action.RequiresSupervision()) {
			return TaskWork{}, argumentProblem{"", "action", "task"}
		}
		return TaskWork{Workflow: action}, err
	}
	args, err := ParseTaskArguments(raw)
	if err != nil {
		return TaskWork{}, err
	}
	return TaskWork{Spec: args.Spec(), Prompt: args.Prompt, Independent: args.Independent}, nil
}

func ParseWorkflowAction(raw json.RawMessage) (*WorkflowAction, error) {
	action, err := parseWorkflowAction(raw)
	if err != nil {
		return nil, InvalidSelection
	}
	return action, nil
}

func parseWorkflowAction(raw json.RawMessage) (*WorkflowAction, error) {
	var a WorkflowAction
	var state, review string
	var checks []json.RawMessage
	fields, err := decodeAction(raw, "task", true, map[string]any{
		"action": &a.Action, "state_seq": &state, "review_seq": &review, "after_id": &a.AfterID,
		"node_id": &a.NodeID, "task_id": &a.TaskID, "model": &a.Model, "edge_id": &a.EdgeID, "outputs": &a.Outputs,
		"brief": &a.Brief, "checks": &checks, "attempt_no": &a.AttemptNo, "port_id": &a.PortID,
		"question": &a.Question, "issue": &a.Issue, "basis": &a.Basis, "scope": &a.Scope,
	})
	if err != nil {
		return nil, err
	}
	if a.Action != "state" {
		a.StateSeq = workflowSequence(state)
		if a.StateSeq == 0 {
			return nil, argumentProblem{a.Action, "state_seq", "value"}
		}
	}
	if fields["node_id"] == nil && (a.Action == "step" || a.Action == "state" || a.Action == "ask") && !ValidProfileID(a.NodeID) {
		return nil, argumentProblem{a.Action, "node_id", "value"}
	}
	switch a.Action {
	case "state":
		if fields["after_id"] == nil && !SelectionValue(a.AfterID) {
			return nil, argumentProblem{a.Action, "after_id", "value"}
		}
	case "seed":
		if !validSeedOutputs(a.Outputs) {
			return nil, argumentProblem{a.Action, "outputs", "value"}
		}
	case "step":
		if fields["brief"] == nil && !validWorkflowText(a.Brief, MaxWorkflowBriefBytes) {
			return nil, argumentProblem{a.Action, "brief", "value"}
		}
		if fields["model"] == nil {
			if _, _, ok := SplitModelRef(a.Model); !ok || a.TaskID != "" {
				return nil, argumentProblem{a.Action, "model", "value"}
			}
		}
		if fields["task_id"] == nil && !SelectionValue(a.TaskID) {
			return nil, argumentProblem{a.Action, "task_id", "value"}
		}
		if a.NodeID == "" && a.TaskID == "" {
			return nil, argumentProblem{a.Action, "node_id", "target"}
		}
	case "rework":
		a.ReviewSeq = workflowSequence(review)
		if !ValidProfileID(a.EdgeID) {
			return nil, argumentProblem{a.Action, "edge_id", "value"}
		}
		if a.ReviewSeq == 0 {
			return nil, argumentProblem{a.Action, "review_seq", "value"}
		}
	case "complete":
		if fields["checks"] == nil {
			a.Checks = parseWorkflowChecks(checks)
			if a.Checks == nil {
				return nil, argumentProblem{a.Action, "checks", "value"}
			}
		}
	case "ask":
		if a.AttemptNo <= 0 {
			return nil, argumentProblem{a.Action, "attempt_no", "value"}
		}
		if !ValidProfileID(a.PortID) {
			return nil, argumentProblem{a.Action, "port_id", "value"}
		}
		if !validWorkflowText(a.Question, MaxWorkflowNoteBytes) {
			return nil, argumentProblem{a.Action, "question", "value"}
		}
	case "request_decision":
		for _, field := range []struct{ name, text string }{{"issue", a.Issue}, {"basis", a.Basis}, {"scope", a.Scope}} {
			if !validWorkflowText(field.text, MaxWorkflowNoteBytes) {
				return nil, argumentProblem{a.Action, field.name, "value"}
			}
		}
	}
	return &a, nil
}

func validWorkflowText(text string, limit int) bool {
	return len(text) <= limit && strings.TrimSpace(text) != "" && !strings.ContainsRune(text, 0)
}

// The host resolves the actual requirement and delivery in the current tree.
func parseWorkflowChecks(items []json.RawMessage) []WorkflowCheck {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(items))
	checks := make([]WorkflowCheck, len(items))
	for i, raw := range items {
		check := &checks[i]
		var seq string
		var evidence json.RawMessage
		fields := map[string]any{"requirement_seq": &seq, "verdict": &check.Verdict, "basis": &check.Basis, "evidence_ref": &evidence}
		if decodeTaskFields(raw, fields) != nil || fields["basis"] == nil && !validWorkflowText(check.Basis, MaxWorkflowNoteBytes) {
			return nil
		}
		check.RequirementSeq = workflowSequence(seq)
		if check.RequirementSeq == 0 || seen[check.RequirementSeq] {
			return nil
		}
		seen[check.RequirementSeq] = true
		switch check.Verdict {
		case "verified":
			if check.Basis == "" || evidence == nil {
				return nil
			}
		case "unverified", "failed":
		default:
			return nil
		}
		if evidence != nil {
			var ref WorkflowEvidenceRef
			if decodeTaskFields(evidence, map[string]any{"node_id": &ref.NodeID, "attempt_no": &ref.AttemptNo, "port_id": &ref.PortID}) != nil ||
				!ValidProfileID(ref.NodeID) || ref.AttemptNo < 1 || !ValidProfileID(ref.PortID) {
				return nil
			}
			check.EvidenceRef = &ref
		}
	}
	return checks
}

func workflowSequence(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0
	}
	return n
}

// Preserve the original bytes for the host's modality, path and content checks.
func validSeedOutputs(raw json.RawMessage) bool {
	var outputs []json.RawMessage
	if json.Unmarshal(raw, &outputs) != nil || len(outputs) == 0 {
		return false
	}
	media := false
	for _, output := range outputs {
		var port, typ, modality string
		var text, path *string
		if decodeTaskFields(output, map[string]any{
			"port_id": &port, "type_id": &typ, "modality": &modality, "text": &text, "path": &path,
		}) != nil || !ValidProfileID(port) || !ValidProfileID(typ) {
			return false
		}
		switch modality {
		case "text":
			if (text == nil) == (path == nil) {
				return false
			}
		case "image", "video":
			if media || text != nil || path != nil {
				return false
			}
			media = true
		default:
			return false
		}
	}
	return true
}
