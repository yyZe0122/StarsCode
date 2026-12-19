package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/skillcatalog"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func (e *Engine) registerSkills(lang promptlang.Language, r *tools.Registry, catalog *skillcatalog.Catalog) {
	if !e.Config.SkillsEnabled() {
		return
	}
	r.Register(tools.Tool{Name: "skills_list", ReadOnly: true, Description: lang.Text("列出文件技能及其说明。用 skill_view 加载选定的技能正文。", "List file skills and descriptions. Load a selected body with skill_view."), Schema: tools.Schema(`{}`), Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
		return catalog.Skills(), nil
	}})
	r.Register(tools.Tool{Name: "skill_view", ReadOnly: true, Description: lang.Text("加载 SKILL.md 正文或该技能目录内的关联文件。", "Load a SKILL.md body, or a linked file within that skill directory."), Schema: tools.Schema(`{"id":{"type":"string"},"file_path":{"type":"string"}}`, "id"), Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
		var a struct {
			ID   string `json:"id"`
			File string `json:"file_path"`
		}
		if err := tools.Decode(raw, &a); err != nil {
			return nil, err
		}
		var b []byte
		var err error
		if a.File != "" {
			b, err = catalog.ReadLinked(a.ID, a.File)
		} else {
			b, err = catalog.Read(a.ID)
		}
		return string(b), err
	}})
}

func (e *Engine) Skills(workspace string) (*skillcatalog.Catalog, []skillcatalog.Diagnostic) {
	return e.skills(workspace, nil)
}

func (e *Engine) skills(workspace string, worktree *os.Root) (*skillcatalog.Catalog, []skillcatalog.Diagnostic) {
	if !e.Config.SkillsEnabled() {
		return &skillcatalog.Catalog{}, nil
	}
	roots := []skillcatalog.Root{{Path: filepath.Join(e.ConfigDir, "skills"), Source: skillcatalog.SourceUser}}
	project := filepath.Join(workspace, ".starscode", "skills")
	if worktree != nil {
		env := tools.Env{Workspace: workspace, Worktree: worktree}
		var err error
		project, err = env.FilePath(filepath.Join(".starscode", "skills"))
		if err != nil {
			catalog, diagnostics := skillcatalog.DiscoverWithObserver(roots, e.observeScan)
			return catalog, append(diagnostics, skillcatalog.Diagnostic{Path: ".starscode/skills", Err: err})
		}
	}
	roots = append(roots, skillcatalog.Root{Path: project, Source: skillcatalog.SourceProject})
	return skillcatalog.DiscoverWithObserver(roots, e.observeScan)
}

func expandSkill(lang promptlang.Language, catalog *skillcatalog.Catalog, command, id string) (string, error) {
	if _, ok := catalog.Get(id); !ok {
		for _, skill := range catalog.Skills() {
			if len(skill.ID) > len(id) && (command == skill.ID || strings.HasPrefix(command, skill.ID+" ")) {
				id = skill.ID
			}
		}
	}
	body, err := catalog.Read(id)
	if err != nil {
		return "", err
	}
	args := strings.TrimPrefix(command[len(id):], " ")
	return fmt.Sprintf(lang.Text("请使用技能 %s：\n%s\n\n%s", "Use skill %s:\n%s\n\n%s"), id, body, args), nil
}

const (
	maxSkillPromptTokens = 2048
	skillPromptHeading   = "\n\nAvailable skills (load with skill_view):\n"
	skillPromptOmitted   = "More skills are available via skills_list and skill_view.\n"
)

func skillCatalogBudget(window contextpack.Budget, toolTokens int64) int64 {
	if !window.Known {
		return maxSkillPromptTokens
	}
	return min(maxSkillPromptTokens, max(0, window.Tokens-toolTokens)/8)
}

func skillPrompt(lang promptlang.Language, catalog *skillcatalog.Catalog, budget int64) string {
	skills := catalog.Skills()
	if budget <= 0 || len(skills) == 0 {
		return ""
	}
	omitted := lang.Text("可用 skills_list 和 skill_view 查看更多技能。\n", skillPromptOmitted)
	omittedOnly := "\n\n" + omitted
	best := ""
	if contextpack.EstimateText(omittedOnly) <= budget {
		best = omittedOnly
	}
	var prompt strings.Builder
	prompt.WriteString(lang.Text("\n\n可用技能（用 skill_view 加载）：\n", skillPromptHeading))
	for _, skill := range skills {
		prompt.WriteString(skill.ID)
		prompt.WriteString(": ")
		prompt.WriteString(skill.Description)
		prompt.WriteByte('\n')
		if contextpack.EstimateText(prompt.String()) > budget {
			return best
		}
		if withNotice := prompt.String() + omitted; contextpack.EstimateText(withNotice) <= budget {
			best = withNotice
		}
	}
	return prompt.String()
}
