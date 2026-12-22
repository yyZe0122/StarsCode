package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/skillcatalog"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

// Match escaped backslashes and complete pairs before lone surrogates, which
// encoding/json would otherwise replace with U+FFFD.
var questionEscapes = regexp.MustCompile(`\\\\|\\u(?:[dD][89aAbB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}|[dD][89a-fA-F][0-9a-fA-F]{2})`)

func validHostedQuestionJSON(raw json.RawMessage) bool {
	if !utf8.Valid(raw) {
		return false
	}
	for _, escaped := range questionEscapes.FindAll(raw, -1) {
		if len(escaped) == len(`\ud800`) {
			return false
		}
	}
	return true
}

// Optional capabilities are assembled explicitly; the file/shell registry remains the core.
func (e *Engine) registry(s session.Session, options RunOptions, catalog *skillcatalog.Catalog, budget *runBudget) *tools.Registry {
	lang := options.PromptLanguage
	r := tools.NewFor(lang, &e.fileVersions)
	e.registerWeb(r)
	e.registerSkills(lang, r, catalog)
	if options.Ask != nil {
		description := lang.Text("向用户提出一个具体问题，可提供选项或允许多选。", "Ask the user a focused question, optionally with choices or multiple selections.")
		schema := tools.Schema(`{"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}},"multiple":{"type":"boolean"}}`, "question")
		r.Register(tools.Tool{Name: "ask_user", ReadOnly: true, Description: description, Schema: schema, Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
			hosted := options.Tasks.BindInteractionClock != nil
			if hosted && !validHostedQuestionJSON(raw) {
				return nil, errors.New(lang.Text("提问参数必须使用 UTF-8 编码", "question arguments must be UTF-8"))
			}
			var args struct {
				Question string    `json:"question"`
				Options  []*string `json:"options"`
				Multiple bool      `json:"multiple"`
			}
			if err := tools.Decode(raw, &args); err != nil {
				return nil, err
			}
			if strings.TrimSpace(args.Question) == "" || len(args.Options) > 12 {
				return nil, errors.New(lang.Text("必须提供 question，最多可有 12 个选项", "question is required; at most 12 options"))
			}
			q := Question{Question: args.Question, Multiple: args.Multiple}
			if args.Options != nil {
				q.Options = make([]string, len(args.Options))
				for i, option := range args.Options {
					if option == nil {
						return nil, fmt.Errorf(lang.Text("options[%d] 必须是字符串", "options[%d] must be a string"), i)
					}
					q.Options[i] = *option
				}
			}
			if !hosted {
				if err := budget.pause(ctx); err != nil {
					return nil, err
				}
				defer budget.resume()
			}
			answer, err := options.Ask(ctx, q)
			return tools.Result{Text: answer}, err
		}})
	}
	e.registerTask(r, s, options, budget)
	if options.notebookEnabled(s) {
		star := options.Tasks.WorkflowStar
		description, schema := driver.HostToolText(lang, "task_notebook", star)
		r.Register(tools.Tool{
			// ReadOnly concerns the workspace. Only the host may update the tree.
			Name: "task_notebook", ReadOnly: true, RootOnly: true,
			Description: description, Schema: json.RawMessage(schema),
			Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				args, err := driver.ParseNotebookArgs(raw, star)
				if err != nil {
					return nil, err
				}
				page, err := options.Notebook.Call(ctx, args)
				return privateToolPage(ctx, page), err
			},
		})
	}
	if options.RecallContext != nil && s.ParentID == "" && options.Tasks.Parent.TaskID == options.Tasks.Parent.TreeID &&
		!options.Tasks.WorkflowStar && !options.WorkflowPlanet && !options.Candidate && options.WriteImage == nil {
		description, schema := driver.HostToolText(lang, "recall_context", false)
		r.Register(tools.Tool{
			Name: "recall_context", ReadOnly: true, RootOnly: true,
			Description: description, Schema: json.RawMessage(schema),
			Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				args, err := driver.ParseRecallArgs(raw)
				if err != nil {
					return nil, err
				}
				page, err := options.RecallContext.Read(ctx, args)
				return privateToolPage(ctx, page), err
			},
		})
	}
	if options.GenerateImage != nil && s.ParentID == "" && !options.Tasks.WorkflowStar && !options.WorkflowPlanet && options.WriteImage == nil {
		description, schema := driver.HostToolText(lang, "generate_image", false)
		r.Register(tools.Tool{
			Name: "generate_image", ReadOnly: true, RootOnly: true,
			Description: description, Schema: json.RawMessage(schema),
			Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				args, err := driver.ParseImageArguments(raw)
				if err != nil {
					return nil, err
				}
				usage, err := options.GenerateImage(ctx, args, budget.claim)
				return tools.Result{Text: driver.ImageGeneratedText(lang), Usage: usage}, err
			},
		})
	}
	e.registerMCP(lang, r)
	return r
}

func (o RunOptions) notebookEnabled(s session.Session) bool {
	if o.Notebook == nil || s.ParentID != "" || o.taskParentID != "" || !o.Tasks.Parent.IsRoot() || o.WorkflowPlanet || o.WriteImage != nil {
		return false
	}
	return !o.Candidate || o.CandidateRootBudget != nil && !o.Tasks.WorkflowStar && o.Rules != nil && o.Rules.HasProfile() &&
		o.Selection != nil && o.Selection.Driver == driver.NativeID && o.Selection.BackendRef == s.ID
}

func privateToolPage(ctx context.Context, page driver.RecallResult) tools.Result {
	if received := page.Received; received != nil {
		// Execute cancels its context on return. Keep only the absolute cutoff.
		deadline, _ := ctx.Deadline()
		page.Received = func() error {
			if !time.Now().Before(deadline) {
				return nil
			}
			return received()
		}
	}
	return tools.Result{Text: page.JSON, Recall: &page}
}
