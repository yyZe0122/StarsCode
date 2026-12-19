package providerconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// ModelRule holds a single physical model document. Keys never enter paths.
// The Core supplies the resolved roots and a version bound to its saved catalog.
type ModelRule struct {
	config, workspace, basis, model string
	scope                           driver.Scope
	index                           ruleIndex
	indexRaw, alias, raw            string
	shared                          bool
}

func (r ModelRule) Text() string { return ruleText(r.raw) }
func (r ModelRule) Mapped() bool { return r.alias != "" }
func (r ModelRule) Shared() bool { return r.shared }

func (r ModelRule) Revision() string {
	return ruleDigest(r.basis, string(r.scope), r.model, r.indexRaw, r.raw)
}

func ruleDigest(parts ...string) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The project and config must be distinct even if one uses a volume GUID.
func checkRuleRoots(config, workspace string) error {
	project := filepath.Join(workspace, ".starscode")
	if pathsecurity.Contains(config, project) || pathsecurity.Contains(project, config) {
		return ErrUnsafe
	}
	check := func(root, path string) error {
		info, err := os.Stat(root)
		if err != nil {
			return err
		}
		for {
			parent, err := os.Stat(path)
			if err != nil {
				return err
			}
			if os.SameFile(info, parent) {
				return ErrUnsafe
			}
			if filepath.Dir(path) == path {
				return nil
			}
			path = filepath.Dir(path)
		}
	}
	if err := check(config, workspace); err != nil {
		return err
	}
	dir, err := ruleComponent(workspace, ".starscode", true)
	if err != nil || dir == "" {
		return err
	}
	return check(dir, config)
}

func (r ModelRule) directory(create bool) (string, error) {
	dir, parts := r.config, []string{"agents"}
	if r.scope == driver.ProjectScope {
		dir, parts = r.workspace, []string{".starscode", "agents"}
	}
	for _, part := range parts {
		next, err := ruleComponent(dir, part, true)
		if err == nil && next == "" && create {
			if err := os.Mkdir(filepath.Join(dir, part), 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			next, err = ruleComponent(dir, part, true)
			if err == nil && next == "" {
				return "", ErrConflict
			}
		}
		if err != nil || next == "" {
			return "", err
		}
		dir = next
	}
	return dir, nil
}

func ReadModelRule(config, workspace, basis string, scope driver.Scope, model string, observe injectscan.Observer) (ModelRule, error) {
	r := ModelRule{config: config, workspace: workspace, basis: basis, scope: scope, model: model, index: make(ruleIndex)}
	if _, _, ok := driver.SplitModelRef(model); !ok || scope != driver.GlobalScope && scope != driver.ProjectScope ||
		scope == driver.ProjectScope && workspace == "" || !filepath.IsAbs(config) {
		return r, ErrInvalid
	}
	// Resolve the endpoint spelling exactly as resolveRules does (on Windows
	// the endpoint may use a volume GUID instead of a drive letter).
	root, err := pathsecurity.ResolveExisting(config)
	if err != nil {
		return r, err
	}
	r.config = root
	if workspace != "" {
		if err := checkRuleRoots(root, workspace); err != nil {
			return r, err
		}
	}
	agents, err := r.directory(false)
	if err != nil || agents == "" {
		return r, err
	}
	raw, found, err := readRuleFile(agents, "index.json")
	if err != nil || !found {
		return r, err
	}
	r.indexRaw = raw
	r.index, err = parseRuleIndex(ruleText(raw))
	if err != nil {
		return r, driver.RulesError
	}
	r.alias = r.index["model"][model]
	if r.alias == "" {
		return r, nil
	}
	for name, mapping := range r.index {
		for key, alias := range mapping {
			if alias == r.alias && (name != "model" || key != model) {
				r.shared = true
			}
		}
	}
	dir, err := ruleComponent(agents, r.alias, true)
	if err != nil {
		return r, err
	}
	if dir == "" {
		return r, driver.RulesError
	}
	r.raw, found, err = readRuleFile(dir, AgentsFilename)
	if err != nil {
		return r, err
	}
	if !found {
		return r, driver.RulesError
	}
	_, err = parseRuleDocument(r.Text(), driver.RuleSource{}, "", observe)
	if err != nil {
		return r, driver.RulesError
	}
	return r, nil
}

// Only the selected level changes. An alias shared with another level still
// contributes the original bytes there. Missing levels are inserted in order.
type modelRulePreview struct {
	document ruleDocument
	inputs   hash.Hash
}

func (p *modelRulePreview) record(level driver.RuleLevel, file, raw string) {
	p.inputs.Write([]byte(ruleDigest(string(level), file, raw)))
}

func (p *modelRulePreview) apply(docs []ruleDocument) []ruleDocument {
	level := p.document.source.Level
	i := 0
	for i < len(docs) && docs[i].source.Level.Priority() < level.Priority() {
		i++
	}
	return slices.Insert(docs, i, p.document)
}

type ModelRuleChange struct {
	original    ModelRule
	alias, text string
	index       []byte
	preview     string
	summary     driver.RuleSummary
}

func (change ModelRuleChange) PreviewRevision() string     { return change.preview }
func (change ModelRuleChange) Summary() driver.RuleSummary { return change.summary.Clone() }

func (r ModelRule) Prepare(lang promptlang.Language, text string, selected driver.Selection, ref *driver.ProfileRef, prompt string, observe injectscan.Observer) (ModelRuleChange, error) {
	change := ModelRuleChange{original: r, text: text, alias: r.alias}
	if selected.Model != r.model || len(text) > driver.MaxRuleFileBytes || !utf8.ValidString(text) || ref != nil && !ref.Valid() {
		return change, ErrInvalid
	}
	level := driver.GlobalModelRules
	if r.scope == driver.ProjectScope {
		level = driver.ProjectModelRules
	}
	// A stable, opaque alias keeps preview and publication identical. Never
	// reuse a pre-existing directory, even if it is not currently indexed.
	if !r.Mapped() || r.shared {
		change.alias = "rule-" + ruleDigest(r.Revision(), text)[:32]
		index := maps.Clone(r.index)
		index["model"] = maps.Clone(index["model"])
		for _, mapping := range index {
			for _, alias := range mapping {
				if alias == change.alias {
					return change, ErrConflict
				}
			}
		}
		if index["model"] == nil {
			index["model"] = make(map[string]string)
		}
		index["model"][r.model] = change.alias
		change.index, _ = json.Marshal(index)
		if len(change.index) > driver.MaxRuleFileBytes {
			return change, ErrInvalid
		}
	}
	source := driver.RuleSource{Level: level, File: "agents/" + change.alias + "/" + AgentsFilename}
	doc, err := parseRuleDocument(ruleText(text), source, lang, observe)
	if err != nil {
		return change, ErrInvalid
	}
	draft := modelRulePreview{document: doc, inputs: sha256.New()}
	bundle, err := resolveRules(lang, r.config, r.workspace, selected, ref, prompt, observe, &draft, nil)
	if err != nil {
		return change, err
	}
	change.summary = bundle.Summary()
	summary, _ := json.Marshal(change.summary)
	change.preview = ruleDigest(r.Revision(), text, selected.Driver, selected.Role, string(lang), hex.EncodeToString(draft.inputs.Sum(nil)), string(summary))
	return change, nil
}

// Publish serializes edits of a shared project across Core instances. Readers
// always see a complete body. A new index is the last visible change.
func (change ModelRuleChange) Publish(observe injectscan.Observer) (string, error) {
	r := change.original
	agents, err := r.directory(true)
	if err != nil {
		return "", err
	}
	lock := filepath.Join(agents, ".index.lock")
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return "", ErrConflict
	}
	if err != nil {
		return "", err
	}
	defer os.Remove(lock)
	defer f.Close()
	check := func() error {
		now, err := ReadModelRule(r.config, r.workspace, r.basis, r.scope, r.model, observe)
		if err != nil {
			return err
		}
		if now.Revision() != r.Revision() {
			return ErrConflict
		}
		return nil
	}
	if err := check(); err != nil {
		return "", err
	}
	dir := filepath.Join(agents, change.alias)
	if change.index != nil {
		if err := os.Mkdir(dir, 0700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return "", ErrConflict
			}
			return "", err
		}
		published := false
		defer func() {
			if !published {
				if raw, found, err := readRuleFile(dir, AgentsFilename); err == nil && found && raw == change.text {
					_ = os.Remove(filepath.Join(dir, AgentsFilename))
				}
				_ = os.Remove(dir)
			}
		}()
		if err := publishRuleFile(dir, AgentsFilename, []byte(change.text), nil); err != nil {
			return "", err
		}
		if err := publishRuleFile(agents, "index.json", change.index, func() error {
			raw, found, err := readRuleFile(dir, AgentsFilename)
			if err != nil || !found || raw != change.text {
				return ErrConflict
			}
			return check()
		}); err != nil {
			return "", err
		}
		published = true
		r.indexRaw = string(change.index)
	} else if err := publishRuleFile(dir, AgentsFilename, []byte(change.text), check); err != nil {
		return "", err
	}
	r.raw = change.text
	return r.Revision(), nil
}

func publishRuleFile(dir, name string, data []byte, check func() error) error {
	tmp, err := privateTemp(dir)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}
