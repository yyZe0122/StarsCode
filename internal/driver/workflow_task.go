package driver

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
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
}

const WorkflowTaskDescription = `Supervise one action at a time. When blocked, report the reason and human_actions, end this turn and wait for the user. Do not repeat step. Read state, passing next_after_id as after_id until no more pages remain. Use the latest state_seq for every change. If it changes during paging, start reading again. When can_seed is true in the first turn, collect all seed_outputs across pages before stepping. Call seed once with outputs covering every declared port exactly once. Copy port_id, type_id and modality unchanged. Only for an exact {"port_id":"task_summary","type_id":"task_summary","modality":"text"} declaration, supply a nonblank "text" field summarizing only this task's goal, constraints and deliverables for the connected inputs. Never copy the full history or invent a port. Preserve the purpose of other text ports. For image or video copy only the three fields. The host supplies the bound attachment. For a ready auto_model planet use state with node_id to list eligible models, keeping node_id when paging with next_after_id. Choose by task and capabilities and copy one exact model into its first step. Omit model to accept the preselection. Never specify model for any other step. Use step with node_id or task_id or both, rework with edge_id and review_seq, or complete when can_complete is true.`

func workflowTaskDescription(lang promptlang.Language) string {
	return lang.Text(`每次只执行一个监督动作。若有 blocked，说明阻塞原因和用户可用的 human_actions，结束本轮等待用户处理，不要重复 step。用 state 查看进度，把 next_after_id 作为 after_id 逐页读完。每次变更必须使用最新 state_seq，翻页期间序号有变就从头重读。首轮 can_seed 为真时，先读齐各页全部 seed_outputs，再推进节点。只调用一次 seed，在 outputs 中逐一发布所有声明端口，每个恰好一次。原样复制 port_id、type_id 和 modality。仅对精确声明 {"port_id":"task_summary","type_id":"task_summary","modality":"text"}，用非空白的 "text" 字段只概括本次任务的目标、约束和交付要求，供相连的输入使用。禁止复制全部历史或虚构端口。其他文本端口保留各自用途。图片或视频只复制上述三个字段，由宿主提供已绑定的附件。对已就绪的 auto_model 行星，用 state 加 node_id 查询可用模型，按 next_after_id 翻页时保留 node_id。按任务和能力选出一个模型，将完整引用原样填入首次 step 的 model，省略则接受预选。其他 step 禁止指定 model。用 node_id 或 task_id 或两者一起发起 step，用 edge_id 和 review_seq 发起 rework，can_complete 为真时用 complete 申请完成。`, WorkflowTaskDescription)
}

var WorkflowTaskSchema = workflowTaskSchema(promptlang.EN)

func workflowTaskSchema(lang promptlang.Language) string {
	id := taskIdentifierSchema(lang)
	return `{"type":"object","required":["action"],"additionalProperties":false,"properties":{
"action":{"type":"string","enum":["state","seed","step","rework","complete"]},
"state_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
"after_id":{"type":"string","minLength":1},
"node_id":` + id + `,
"task_id":{"type":"string","minLength":1},
"model":{"type":"string","minLength":1,"description":"` + lang.Text("仅在 auto_model 行星首次 step 时可用。原样复制该节点的 state 所列模型引用。", "Only on the first step for an auto_model planet. Use an exact reference from state for this node.") + `"},
"edge_id":` + id + `,
"review_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
"outputs":{"type":"array","minItems":1,"items":{"type":"object","additionalProperties":false,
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
	if workflowStar {
		action, err := ParseWorkflowAction(raw)
		return TaskWork{Workflow: action}, err
	}
	args, err := ParseTaskArguments(raw)
	if err != nil {
		return TaskWork{}, err
	}
	return TaskWork{Spec: args.Spec(), Prompt: args.Prompt, Independent: args.Independent}, nil
}

func ParseWorkflowAction(raw json.RawMessage) (*WorkflowAction, error) {
	// The discriminator selects an allowlist. Decode the full object again
	// against it so aliases, duplicates and keys from other actions fail.
	var tag struct {
		Action string `json:"action"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &tag) != nil {
		return nil, InvalidSelection
	}
	var a WorkflowAction
	var state, review string
	fields := map[string]any{"action": &a.Action}
	if tag.Action != "state" {
		fields["state_seq"] = &state
	}
	switch tag.Action {
	case "state":
		fields["after_id"], fields["node_id"] = &a.AfterID, &a.NodeID
	case "seed":
		fields["outputs"] = &a.Outputs
	case "step":
		fields["node_id"], fields["task_id"], fields["model"] = &a.NodeID, &a.TaskID, &a.Model
	case "rework":
		fields["edge_id"], fields["review_seq"] = &a.EdgeID, &review
	case "complete":
	default:
		return nil, InvalidSelection
	}
	if err := decodeTaskFields(raw, fields); err != nil {
		return nil, err
	}
	if a.Action != "state" {
		a.StateSeq = workflowSequence(state)
		if a.StateSeq == 0 {
			return nil, InvalidSelection
		}
	}
	switch a.Action {
	case "state":
		if fields["after_id"] == nil && !SelectionValue(a.AfterID) ||
			fields["node_id"] == nil && !ValidProfileID(a.NodeID) {
			return nil, InvalidSelection
		}
	case "seed":
		if !validSeedOutputs(a.Outputs) {
			return nil, InvalidSelection
		}
	case "step":
		if fields["model"] == nil {
			if _, _, ok := SplitModelRef(a.Model); !ok || a.TaskID != "" {
				return nil, InvalidSelection
			}
		}
		if a.NodeID == "" && a.TaskID == "" ||
			fields["node_id"] == nil && !ValidProfileID(a.NodeID) ||
			fields["task_id"] == nil && !SelectionValue(a.TaskID) {
			return nil, InvalidSelection
		}
	case "rework":
		a.ReviewSeq = workflowSequence(review)
		if !ValidProfileID(a.EdgeID) || a.ReviewSeq == 0 {
			return nil, InvalidSelection
		}
	}
	return &a, nil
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
