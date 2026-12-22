package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

// PermissionRules is the configuration form. Parse once per snapshot. Tool
// names are case-insensitive. File globs use /, * within a component and **
// across components. A bare filename matches at any depth, ./ anchors at the
// workspace, and glob/grep also check each traversed entry. Shell globs
// match a whole command. mcp(server) and mcp(server/*) cover a server,
// mcp(server:tool) and mcp(server/tool) select the actual case-sensitive tool.
type PermissionRules struct {
	Deny  []string `json:"deny,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Allow []string `json:"allow,omitempty"`
}

type permissionDecision string

const (
	deny  permissionDecision = "deny"
	ask   permissionDecision = "ask"
	allow permissionDecision = "allow"
)

type permissionRule struct {
	decision permissionDecision
	label    string
	tool     string
	matcher  *regexp.Regexp
	baseOnly bool
	absolute bool
	subtree  bool
}

// ParsedPermissionRules is immutable and safe to share between turns.
type ParsedPermissionRules struct {
	rules   []permissionRule
	summary driver.PermissionRuleSummary
}

func (p *ParsedPermissionRules) Summary() driver.PermissionRuleSummary {
	if p == nil {
		return driver.PermissionRuleSummary{}
	}
	return p.summary
}

func ParsePermissionRules(config PermissionRules) (*ParsedPermissionRules, error) {
	p := &ParsedPermissionRules{}
	var canonical, denied []string
	wholeTools := len(config.Ask) == 0
	for _, table := range []struct {
		action permissionDecision
		values []string
	}{{deny, config.Deny}, {ask, config.Ask}, {allow, config.Allow}} {
		for i, raw := range table.values {
			rule, name, err := parsePermissionRule(raw)
			if err != nil {
				return nil, fmt.Errorf("permissions.%s[%d]: %w", table.action, i, err)
			}
			rule.decision = table.action
			rule.label = raw
			p.rules = append(p.rules, rule)
			canonical = append(canonical, string(table.action)+":"+name)
			if table.action == deny {
				wholeTools = wholeTools && rule.matcher == nil
				denied = append(denied, rule.tool)
			}
		}
	}
	slices.Sort(canonical)
	p.summary.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(slices.Compact(canonical), "\n"))))
	p.summary.Restricted = len(config.Deny)+len(config.Ask) != 0
	if wholeTools {
		slices.Sort(denied)
		p.summary.DeniedTools = strings.Join(slices.Compact(denied), ",")
	}
	return p, nil
}

var mcpServerPattern = regexp.MustCompile(`^[a-zA-Z0-9_*-]+$`)

func parsePermissionRule(raw string) (permissionRule, string, error) {
	var r permissionRule
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return r, "", errors.New("invalid rule text")
	}
	name, spec, hasSpec := strings.Cut(strings.TrimSpace(raw), "(")
	if hasSpec {
		var closed bool
		spec, closed = strings.CutSuffix(spec, ")")
		if !closed || strings.ContainsAny(spec, "()") || strings.TrimSpace(spec) == "" {
			return r, "", errors.New("expected Tool or Tool(nonempty specifier)")
		}
	}
	r.tool = strings.ToLower(name)
	switch r.tool {
	case "bash", "powershell":
		r.tool = "shell"
	case "read", "write", "edit", "glob", "grep", "shell", "mcp":
	case "task", "list_models", "ask_user", "skills_list", "skill_view", "web_search", "web_extract", "generate_image", "recall_context", "task_notebook":
		if hasSpec {
			return r, "", fmt.Errorf("%s does not accept a specifier", r.tool)
		}
	default:
		if !strings.HasPrefix(r.tool, "mcp_") || hasSpec || len(name) == 4 {
			return r, "", errors.New("missing or unknown tool name")
		}
		r.tool, spec, hasSpec = "mcp", name[4:], true
	}
	if !hasSpec {
		return r, r.tool, nil
	}
	switch r.tool {
	case "shell":
		spec = strings.TrimSpace(spec)
		r.matcher = commandGlob(spec)
	case "mcp":
		server, tool, ok := strings.Cut(strings.Replace(spec, ":", "/", 1), "/")
		if !ok {
			tool = "*"
		}
		if !mcpServerPattern.MatchString(server) || strings.TrimSpace(tool) == "" || strings.ContainsAny(tool, ":/") {
			return r, "", errors.New("expected mcp(server), mcp(server/*) or mcp(server:tool)")
		}
		spec = server + "/" + tool
		// The remote name is opaque and can itself contain a slash.
		pattern := spec
		if tool == "*" {
			pattern += "*"
		}
		r.matcher = compileIgnorePattern(pattern, true)
	default:
		spec = permissionPathName(spec)
		r.baseOnly = !strings.Contains(spec, "/")
		r.absolute = filepath.IsAbs(spec)
		r.subtree = strings.HasSuffix(spec, "/**")
		pattern := strings.TrimPrefix(spec, "./")
		if pattern == "" || strings.Contains(pattern, `\`) || strings.Contains(pattern, "***") {
			return r, "", errors.New("invalid file glob")
		}
		for part := range strings.SplitSeq(pattern, "/") {
			if part == ".." || part == "." || strings.Contains(part, "**") && part != "**" {
				return r, "", errors.New("file glob must use canonical components and standalone **")
			}
		}
		r.matcher = compileIgnorePattern(fileRuleName(pattern), true)
	}
	if r.matcher == nil {
		return r, "", errors.New("invalid permission glob")
	}
	return r, r.tool + "(" + spec + ")", nil
}

// ResolveExisting retains an explicitly requested Win32 namespace. Compare
// its DOS/UNC spelling with the ordinary workspace spelling.
func permissionPathName(path string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" && (strings.HasPrefix(path, "//?/") || strings.HasPrefix(path, "//./")) {
		if len(path) >= 8 && strings.EqualFold(path[4:8], "unc/") {
			return "//" + path[8:]
		}
		if len(path) > 5 && path[5] == ':' {
			return path[4:]
		}
	}
	return path
}

func fileRuleName(path string) string {
	switch runtime.GOOS {
	case "windows":
		return strings.ToLower(path)
	case "darwin":
		return foldDarwinFileName(path)
	}
	return path
}

func commandGlob(pattern string) *regexp.Regexp {
	// Shell arguments can contain slashes. A terminal " *" also includes
	// the exact command with no trailing arguments.
	if strings.ContainsAny(pattern, "[]") {
		return nil
	}
	prefix, rest := strings.CutSuffix(pattern, " *")
	expression := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(prefix))
	if rest {
		expression += "(?: .*)?"
	}
	if runtime.GOOS == "windows" {
		expression = "(?i)" + expression
	}
	matcher, _ := regexp.Compile("(?s)^" + expression + "$")
	return matcher
}

type permissionTarget struct {
	tool, summary string
	paths         []permissionPath
	commands      []string
	mcp           string
	needsApproval bool
	compound      bool
	searchDir     bool
}

type permissionPath struct {
	root, absolute, relative string
	inside                   bool
}

// Match both the requested entry and its physical destination. A restrictive
// match on either wins. A scoped allowance must cover every spelling.
func (r permissionRule) matches(target permissionTarget) bool {
	if r.tool != target.tool {
		return false
	}
	if r.matcher == nil {
		return true
	}
	switch target.tool {
	case "shell":
		if r.decision == allow {
			return !target.compound && r.matcher.MatchString(target.commands[0])
		}
		return slices.ContainsFunc(target.commands, r.matcher.MatchString)
	case "mcp":
		return r.matcher.MatchString(target.mcp)
	}
	for _, path := range target.paths {
		var name string
		switch {
		case r.absolute:
			name = path.absolute
		case r.baseOnly && (path.inside || r.decision != allow):
			name = filepath.Base(path.absolute)
		case path.inside:
			name = path.relative
		}
		// A subtree restriction also guards opening its directory.
		matched := name != "" && (r.matcher.MatchString(name) ||
			target.searchDir && r.subtree && r.matcher.MatchString(name+"/"))
		if r.decision == allow && !matched || r.decision != allow && matched {
			return matched
		}
	}
	return r.decision == allow && len(target.paths) != 0
}

func (p *ParsedPermissionRules) decide(tier driver.PermissionTier, target permissionTarget) permissionDecision {
	if p != nil {
		for _, rule := range p.rules {
			if rule.matches(target) {
				return rule.decision
			}
		}
	}
	if tier != driver.TierFull && target.needsApproval {
		return ask
	}
	return allow
}

// Automatic delivery has no per-call approval. An ask rule still permits
// the model to request a page through Registry.Execute.
func (p *ParsedPermissionRules) AllowsNotebookContext() bool {
	return p.decide(driver.TierPlan, permissionTarget{tool: "task_notebook"}) == allow
}

// Accept a user supplement only if the supervisor can request both tools.
// An ask rule still applies to each call and never enables automatic delivery.
func (p *ParsedPermissionRules) AllowsWorkflowSupplement() bool {
	task, _ := p.WorkflowToolAccess("task")
	book, _ := p.WorkflowToolAccess("task_notebook")
	return task && book
}

// Both host tools are workspace read-only and have no scoped rule syntax.
// Report only the decision. Execution still goes through authorize.
func (p *ParsedPermissionRules) WorkflowToolAccess(name string) (allowed, approval bool) {
	if name != "task" && name != "task_notebook" {
		return false, false
	}
	decision := p.decide(driver.TierPlan, permissionTarget{tool: name})
	return decision != deny, decision == ask
}

func (t *permissionTarget) file(env Env, path string) error {
	workspace := env.Workspace
	if env.Worktree != nil {
		if _, err := env.FilePath(path); err != nil {
			return err
		}
		workspace = env.Worktree.Name()
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	requested, err := Path(root, path)
	if err != nil {
		return err
	}
	realRoot, err := pathsecurity.ResolveExisting(root)
	if err != nil {
		return err
	}
	resolved, err := pathsecurity.ResolveExisting(requested)
	if err != nil && !(resolved != "" && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	t.summary = fmt.Sprintf("%s %q", t.tool, requested)
	if t.tool == "glob" || t.tool == "grep" {
		info, statErr := os.Stat(requested)
		t.searchDir = statErr == nil && info.IsDir()
	}
	inside := t.addPath(root, requested)
	if requested != resolved || root != realRoot {
		t.summary += fmt.Sprintf(" -> %q", resolved)
		inside = t.addPath(realRoot, resolved)
	}
	// A DOS short path can name the same workspace through a different
	// lexical prefix. Check the physical target and, for publication, the
	// directory entry being replaced (which may itself be a symlink).
	t.needsApproval = !inside
	if (t.tool == "write" || t.tool == "edit") && requested != resolved {
		entry, err := resolveFileTarget(requested)
		if err != nil && !(entry != "" && errors.Is(err, os.ErrNotExist)) {
			return err
		}
		if entry != resolved {
			entryInside := t.addPath(realRoot, entry)
			t.needsApproval = t.needsApproval || !entryInside
		}
	}
	return nil
}

func (t *permissionTarget) addPath(base, path string) bool {
	base, path = permissionPathName(base), permissionPathName(path)
	rel, err := filepath.Rel(base, path)
	inside := err == nil && filepath.IsLocal(rel)
	t.paths = append(t.paths, permissionPath{base, fileRuleName(path), fileRuleName(filepath.ToSlash(rel)), inside})
	return inside
}

// The root has already passed authorization. An approval covers that search
// only for the rules matched there. Prune any further restricted scope rather
// than prompting for every file, even if a broader ask was approved.
func (p *ParsedPermissionRules) searchFilter(root permissionTarget) func(string, bool) bool {
	var restricted []permissionRule
	for _, rule := range p.rules {
		if rule.tool == root.tool && (rule.decision == deny || rule.decision == ask && !rule.matches(root)) {
			restricted = append(restricted, rule)
		}
	}
	if len(restricted) == 0 {
		return nil
	}
	return func(absolute string, dir bool) bool {
		// Search supplies both the displayed entry and its physical target.
		target := permissionTarget{tool: root.tool, searchDir: dir}
		for _, path := range root.paths {
			target.addPath(path.root, absolute)
		}
		for _, rule := range restricted {
			if rule.matches(target) {
				return false
			}
		}
		return true
	}
}

var directProgram = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_+-]*$`)
var powerShellAssignment = regexp.MustCompile(`^(?:(?:\[[\pL\pN_.,+\[\] \t]+\][ \t]*)?\$` +
	`(?:[\pL\pN_:?]+|\{[\pL\pN_.: ?-]+\})[ \t]*(?:[-+*/%]|\?\?)?=[ \t]*)+`)

// Recognize only direct invocations. Both sh and PowerShell can introduce
// another command without a separator, via a keyword or a launcher.
func directShellCommand(words []string) bool {
	if !directProgram.MatchString(words[0]) {
		return false
	}
	switch strings.ToLower(words[0]) {
	case "if", "then", "elif", "else", "fi", "for", "foreach", "while", "until", "do", "done", "case", "esac",
		"select", "function", "switch", "try", "catch", "finally", "trap", "coproc", "time", "return", "throw", "exit",
		"eval", "exec", "source", "command", "builtin", "env", "sudo", "su", "runuser", "nohup", "nice", "timeout", "xargs", "watch",
		"sh", "bash", "dash", "zsh", "ksh", "fish", "cmd", "powershell", "pwsh", "wsl",
		"iex", "invoke-expression", "icm", "invoke-command", "start", "saps", "start-process", "start-job",
		"foreach-object", "invoke-item", "ii", "call", "python", "python3", "py", "node", "perl", "ruby", "awk", "gawk":
		return false
	case "find", "gfind":
		for _, arg := range words[1:] {
			switch arg {
			case "-exec", "-execdir", "-ok", "-okdir":
				return false
			}
		}
	}
	return true
}

// Match deny/ask against literal command positions, including common launchers.
// Unknown expansions never manufacture a match or grant a scoped allowance.
func shellFragments(command string) ([]string, bool) {
	var fragments []string
	simple := true
	var parse func(string, int)
	var invocation func([]string, int)
	invocation = func(words []string, depth int) {
		if len(words) == 0 || depth > 12 {
			return
		}
		literal := strings.Join(words, " ")
		fragments = append(fragments, literal)
		if !directShellCommand(words) {
			simple = false
		}
		program := filepath.Base(words[0])
		if strings.EqualFold(filepath.Ext(program), ".exe") {
			program = program[:len(program)-4]
		}
		if program != words[0] {
			fragments = append(fragments, program+strings.TrimPrefix(literal, words[0]))
		}
		program = strings.ToLower(program)
		args := words[1:]
		if name, _, ok := strings.Cut(words[0], "="); ok && directProgram.MatchString(name) {
			invocation(args, depth+1)
			return
		}
		switch program {
		case "sh", "bash", "dash", "zsh", "ksh", "fish", "cmd", "powershell", "pwsh", "su", "runuser":
			for i, arg := range args {
				flag := strings.ToLower(arg)
				if i+1 < len(args) && (flag == "-command" || flag == "/c" || flag == "/k" || flag == "--command" ||
					strings.HasPrefix(flag, "-") && strings.HasSuffix(flag, "c")) {
					script := args[i+1]
					if program == "cmd" || program == "powershell" || program == "pwsh" {
						script = strings.Join(args[i+1:], " ")
					}
					parse(script, depth+1)
					return
				}
			}
		case "eval", "iex", "invoke-expression":
			parse(strings.Join(args, " "), depth+1)
		case "find", "gfind":
			for i := 0; i < len(args); i++ {
				switch args[i] {
				case "-exec", "-execdir", "-ok", "-okdir":
					end := i + 1
					for end < len(args) && args[end] != ";" && args[end] != "+" {
						end++
					}
					invocation(args[i+1:end], depth+1)
					i = end
				}
			}
		case "if", "elif", "then", "else", "while", "until", "do", "return", "!", "call", "nohup", "builtin", "time",
			"command", "exec", "env", "sudo", "nice", "timeout", "xargs", "watch", "wsl", "start", "saps", "start-process":
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				flag := args[0]
				args = args[1:]
				if flag == "--" {
					break
				}
				if program == "command" && (flag == "-v" || flag == "-V") {
					return
				}
				if len(args) > 0 && launcherOptionValue(program, flag) {
					args = args[1:]
				}
			}
			if program == "timeout" && len(args) > 0 {
				args = args[1:]
			}
			if (program == "start-process" || program == "saps" || program == "start") && len(args) > 1 && strings.EqualFold(args[1], "-ArgumentList") {
				args = append([]string{args[0]}, args[2:]...)
			}
			invocation(args, depth+1)
		}
	}

	parse = func(text string, depth int) {
		if depth > 12 {
			return
		}
		if runtime.GOOS == "windows" && strings.ContainsAny(text, "‘’‚‛“”„‟") {
			simple = false
			text = strings.NewReplacer("‘", "'", "’", "'", "‚", "'", "‛", "'", "“", "\"", "”", "\"", "„", "\"", "‟", "\"").Replace(text)
		}
		var words []string
		var word strings.Builder
		var assignment string
		var quotedValue bool
		finishWord := func() {
			if word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
			}
		}
		finish := func() {
			finishWord()
			if assignment != "" {
				fragments = append(fragments, strings.TrimSpace(assignment+strings.Join(words, " ")))
				assignment = ""
			}
			if !quotedValue {
				invocation(words, depth)
			}
			quotedValue = false
			words = nil
		}
		var quote byte
		var groups []byte
		for i := 0; i < len(text); i++ {
			c := text[i]
			// A PowerShell assignment can start a pipeline without a
			// separator. Recognize it only at a command position, before
			// stripping quotes, including chained and unspaced assignments.
			if quote == 0 && len(words) == 0 && word.Len() == 0 && (c == '$' || c == '[') {
				if prefix := powerShellAssignment.FindString(text[i:]); prefix != "" {
					simple = false
					assignment = prefix
					i += len(prefix) - 1
					continue
				}
			}
			if quote != '\'' {
				if (c == '\\' && runtime.GOOS != "windows" || c == '\x60' && runtime.GOOS == "windows") && i+1 < len(text) {
					simple = false
					i++
					if text[i] != '\n' {
						word.WriteByte(text[i])
					}
					continue
				}
				if c == '\x60' && runtime.GOOS != "windows" {
					simple = false
					if end := strings.IndexByte(text[i+1:], c); end >= 0 {
						parse(text[i+1:i+1+end], depth+1)
						i += end + 1
						continue
					}
				}
				if c == '(' && (quote == 0 || i > 0 && text[i-1] == '$') {
					simple = false
					finish()
					groups = append(groups, quote)
					quote = 0
					continue
				}
			}
			if quote != 0 {
				if c == quote {
					quote = 0
				} else {
					if quote == '"' && c == '$' {
						simple = false
					}
					word.WriteByte(c)
				}
				continue
			}
			switch c {
			case '\'', '"':
				// A quoted value is data. Nested $() and the & call
				// operator still introduce their own command positions.
				if assignment != "" && len(words) == 0 && word.Len() == 0 {
					quotedValue = true
				}
				quote = c
			case ' ', '\t':
				finishWord()
			case '#':
				if word.Len() == 0 {
					simple = false
					for i+1 < len(text) && text[i+1] != '\n' {
						i++
					}
				} else {
					word.WriteByte(c)
				}
			case ';', '|', '&', '\n', '\r', '{', '}', ')':
				simple = false
				finish()
				if c == ')' && len(groups) != 0 {
					quote = groups[len(groups)-1]
					groups = groups[:len(groups)-1]
				}
			case '<', '>':
				simple = false
				finishWord()
			default:
				if strings.ContainsRune("$@*?[]", rune(c)) {
					simple = false
				}
				word.WriteByte(c)
			}
		}
		if quote != 0 {
			simple = false
		}
		finish()
	}
	parse(command, 0)
	return fragments, simple
}

func launcherOptionValue(program, flag string) bool {
	switch program {
	case "env":
		return flag == "-u" || flag == "--unset" || flag == "-C" || flag == "--chdir"
	case "sudo":
		return flag == "-u" || flag == "--user" || flag == "-g" || flag == "--group" || flag == "-D" || flag == "--chdir"
	case "timeout":
		return flag == "-s" || flag == "--signal" || flag == "-k" || flag == "--kill-after"
	case "xargs":
		return flag == "-n" || flag == "-P" || flag == "-I" || flag == "-L" || flag == "-d" || flag == "-s"
	case "nice", "watch":
		return flag == "-n" || flag == "--adjustment" || flag == "--interval"
	}
	return false
}

// Only exact simple inspections are automatically safe in Work. Never infer
// safety from the first word or from one side of a pipeline.
func (t *permissionTarget) shell(command string) error {
	if strings.TrimSpace(command) == "" {
		return errors.New("command is required")
	}
	t.summary = fmt.Sprintf("shell %q", command)
	t.commands = []string{strings.TrimSpace(command)}
	fragments, ok := shellFragments(command)
	t.compound = !ok || len(fragments) != 1
	for _, fragment := range fragments {
		if fragment != t.commands[0] {
			t.commands = append(t.commands, fragment)
		}
	}
	switch t.commands[0] {
	case "pwd", "ls", "ls -l", "ls -a", "ls -la", "git status", "git status --short", "git status -s", "git diff --stat", "git diff --name-only":
		t.needsApproval = t.compound
	default:
		t.needsApproval = true
	}
	return nil
}

func (tool Tool) permissionTarget(env Env, raw json.RawMessage) (permissionTarget, error) {
	t := permissionTarget{tool: tool.Name, summary: tool.Name}
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
		Tool    string `json:"tool"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return t, err
	}
	switch tool.Name {
	case "task":
		if tool.WorkflowTask {
			// Workflow approvals cover a parsed action, never model-supplied text.
			action, err := driver.ParseWorkflowAction(raw)
			if err != nil {
				return t, err
			}
			t.summary += " " + action.Action
		}
	case "glob", "grep":
		path := orSearchRoot(args.Path)
		if err := t.file(env, path); err != nil {
			return t, searchLookupError(path, err)
		}
		return t, nil
	case "read", "edit", "write":
		err := t.file(env, args.Path)
		return t, err
	case "shell":
		err := t.shell(args.Command)
		return t, err
	}
	if server, ok := strings.CutPrefix(tool.Name, "mcp_"); ok {
		t.tool, t.mcp = "mcp", server+"/"+args.Tool
		t.summary = fmt.Sprintf("mcp %q", t.mcp)
		t.needsApproval = args.Tool != ""
		if args.Tool != "" && env.MCPAllowed != nil && !env.MCPAllowed(server, args.Tool) {
			return t, os.ErrPermission
		}
	} else {
		t.needsApproval = !tool.ReadOnly || tool.Effects&^driver.Task != 0
	}
	return t, nil
}

func (tool Tool) authorize(ctx context.Context, env *Env, raw json.RawMessage) error {
	tier := env.PermissionTier
	if env.ReadOnly {
		tier = driver.TierPlan
	}
	if tier == "" {
		tier = driver.TierFull
	}
	if !tier.Valid() {
		return driver.InvalidSelection
	}
	if tier == driver.TierFull && !env.PermissionRules.Summary().Restricted && tool.Effects&driver.MCP == 0 {
		return nil
	}
	target, err := tool.permissionTarget(*env, raw)
	if err != nil {
		return err
	}
	switch env.PermissionRules.decide(tier, target) {
	case deny:
		for i, rule := range env.PermissionRules.rules {
			if rule.decision == deny && rule.matches(target) {
				return fmt.Errorf("%w: matched permissions.deny[%d] %q", os.ErrPermission, i, rule.label)
			}
		}
		return os.ErrPermission
	case ask:
		if env.Approve == nil {
			return driver.ApprovalUnavailable
		}
		decision, err := env.Approve(ctx, driver.ApprovalRequest{Effects: tool.Effects, Summary: target.summary})
		if err != nil {
			return err
		}
		if decision != driver.Allow {
			return os.ErrPermission
		}
		// A user may take time to answer. An approval is for this target only.
		if len(target.paths) != 0 {
			current, err := tool.permissionTarget(*env, raw)
			if err != nil || target.searchDir != current.searchDir || !slices.Equal(target.paths, current.paths) {
				return os.ErrPermission
			}
		}
	}
	if env.PermissionRules != nil && (tool.Name == "grep" || tool.Name == "glob") {
		env.searchAllowed = env.PermissionRules.searchFilter(target)
	}
	return ctx.Err()
}
